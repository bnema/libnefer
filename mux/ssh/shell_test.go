package ssh

import (
	"math/rand/v2"
	"os/exec"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// Every shell that can be the remote one reads each word back literally.
// real I/O: spawns real subprocesses.
func TestRemoteCommandWordsSurviveShells(t *testing.T) {
	words := []string{
		`a\`, "; echo INJECTED; #", "", " ", "-n", "--", "-", `\`, `\\`, `\a`, `a\b`, `\n`,
		`'`, `''`, `"`, `\'`, `'\`, `\"`, `'\''`, `a'\b`, "a\nb", "a\\\nb", "\n", "\t",
		"$HOME", "${HOME}", "$(echo no)", "`echo no`", "!", "!!", "~", "~/x", "*", "?", "[a]",
		"{a,b}", "a;b", "a&b", "a|b", "<a>", "(a)", "#a", "%s", "=a", "é ☃",
	}
	alphabet := []rune("a \\\\\\'''\"\n\t$`!~*?;&|<>()[]{}#%=-é")
	random := rand.New(rand.NewPCG(1, 2))
	for range 4000 {
		word := make([]rune, random.IntN(12))
		for i := range word {
			word[i] = alphabet[random.IntN(len(alphabet))]
		}
		words = append(words, string(word))
	}

	shells := map[string][]string{
		"sh":   nil,
		"bash": {"--norc", "--noprofile"},
		"zsh":  {"-f"},
		"fish": {"--no-config"},
	}
	for shell, flags := range shells {
		t.Run(shell, func(t *testing.T) {
			path, err := exec.LookPath(shell)
			if err != nil && shell != "sh" {
				t.Skipf("%s is not installed", shell)
			}
			require.NoError(t, err)
			for start := 0; start < len(words); start += 100 {
				batch := words[start:min(start+100, len(words))]
				cmd := RemoteCommand("host", CommandOptions{}, batch...)
				script := `printf '%s\0' ` + cmd.Args[len(cmd.Args)-1]
				out, err := exec.Command(path, append(flags, "-c", script)...).Output()
				require.NoError(t, err, "words from %d", start)
				require.Equal(t, batch, strings.Split(strings.TrimSuffix(string(out), "\x00"), "\x00"), "words from %d", start)
			}
		})
	}
}
