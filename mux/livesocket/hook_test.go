package livesocket

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

// runFish runs script in a real fish with its own configuration directory, and
// the given variables on top of an empty environment. It returns what the script
// appended to $out: fish itself writes to its output when a prompt is emitted.
// Without fish the test is skipped, except in CI, where it must run. In a new
// home, the first prompt of fish starts a detached process that writes thousands
// of completions there, after the test: FISH_UNIT_TESTS_RUNNING prevents it.
func runFish(t *testing.T, script string, env ...string) string {
	t.Helper()
	fish, err := exec.LookPath("fish")
	if err != nil {
		if os.Getenv("CI") != "" {
			t.Fatal("fish is not installed, and CI is set")
		}
		t.Skip("fish is not installed")
	}
	home := shortTempDir(t)
	out := filepath.Join(home, "out")
	cmd := exec.CommandContext(t.Context(), fish, "-c", "set -g out "+FishQuote(out)+"\n"+script)
	cmd.Env = append([]string{"FISH_UNIT_TESTS_RUNNING=1", "PATH=" + os.Getenv("PATH"), "HOME=" + home, "XDG_CONFIG_HOME=" + filepath.Join(home, "config"), "XDG_DATA_HOME=" + filepath.Join(home, "data")}, env...)
	output, err := cmd.CombinedOutput()
	require.NoError(t, err, "%s", output)
	result, err := os.ReadFile(out)
	require.NoError(t, err, "%s", output)
	return string(result)
}

// publish writes the hook and the environment file of a session, and returns
// the command that installs the hook and the path of the file.
func publish(t *testing.T, name, content string) (s *Sockets, command, env string) {
	t.Helper()
	s, err := New(shortTempDir(t), name)
	require.NoError(t, err)
	require.NoError(t, s.WriteFishHook())
	require.NoError(t, s.PublishEnvironment(sessionOne, []byte(content)))
	command, ok := s.FishHook(sessionOne)
	require.True(t, ok)
	return s, command, filepath.Join(s.sessionDir(sessionOne), envFileName)
}

// real I/O: a real fish runs the hook; "emit fish_prompt" stands for a prompt,
// and the script rewrites the environment file between two prompts.
func TestFishHookAppliesTheEnvironmentFile(t *testing.T) {
	const launched = "A=1\nB=keep\nC=old\n"
	s, hook, env := publish(t, "app", launched)
	script := hook + `
function publish
    printf '%s\n' $argv >` + FishQuote(env) + `
    emit fish_prompt
end
function show
    printf '%s[%s|%s|%s]\n' $argv[1] "$A" "$B" (set -q C; and echo $C; or echo erased) >>$out
end
printf 'launch[%s]\n' (set -q APP_SHELL_ENV; and echo set; or echo unset) >>$out
emit fish_prompt
show start
publish A=2 B=keep
show follows
set -gx A manual
publish A=3 B=new C=back
show by-hand
set -U D universal
publish A=3 B=new C=back D=session
printf 'gained[%s]\n' $D >>$out
publish A=3 B=new C=back
printf 'lost[%s]\n' $D >>$out
set -g D mine
publish A=3 B=new C=back D=session
printf 'kept[%s]\n' $D >>$out
command rm ` + FishQuote(env) + `
emit fish_prompt
show no-file
`
	got := runFish(t, script, "A=1", "B=keep", "C=old", s.ShellEnvironmentVariable()+"="+launched)

	require.Equal(t, `launch[unset]
start[1|keep|old]
follows[2|keep|erased]
by-hand[manual|new|back]
gained[session]
lost[universal]
kept[mine]
no-file[manual|new|back]
`, got)
}

// real I/O: a real fish runs the hooks of two programs. Each follows its own
// variables. One that both carry follows the program that changes it first: to
// the other one it is then a value that it did not give.
func TestFishHooksOfTwoProgramsDoNotDisturbEachOther(t *testing.T) {
	one, oneHook, oneEnv := publish(t, "one", "A=1\nSHARED=start\n")
	two, twoHook, twoEnv := publish(t, "two", "B=1\nSHARED=start\n")
	script := oneHook + "\n" + twoHook + `
function show
    printf '%s[%s|%s|%s]\n' $argv[1] "$A" "$B" "$SHARED" >>$out
end
printf 'A=2\nSHARED=one\n' >` + FishQuote(oneEnv) + `
emit fish_prompt
show first
printf 'B=2\nSHARED=two\n' >` + FishQuote(twoEnv) + `
emit fish_prompt
show second
printf '' >` + FishQuote(oneEnv) + `
emit fish_prompt
show first-emptied
functions -q __one_hook __two_hook; and echo both-hooks >>$out
`
	got := runFish(t, script, "A=1", "B=1", "SHARED=start",
		one.ShellEnvironmentVariable()+"=A=1\nSHARED=start\n",
		two.ShellEnvironmentVariable()+"=B=1\nSHARED=start\n")

	require.Equal(t, `first[2|1|one]
second[2|2|one]
first-emptied[|2|]
both-hooks
`, got)
}
