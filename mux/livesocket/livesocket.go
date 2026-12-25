// Package livesocket keeps what long-lived shells can follow when the desktop
// or the SSH agent they were started under changes: stable socket addresses,
// which are symlinks that can be repointed, and an environment file that a fish
// prompt hook rereads. It all lives in a private directory:
//
//	<dir>/live/<session>/wayland
//	<dir>/live/<session>/ssh-agent
//	<dir>/live/<session>/env
//	<dir>/live/<name>.fish
//
// A session is any 16-byte key the caller chooses, except the zero key, written
// as 32 lowercase hexadecimal digits. The methods that take a session reject the
// zero key, as Prune would never remove its directory. The name is that of the program: it names the script, its
// fish function and variables, and the variable that hands a shell its launch
// values, so that the hooks of two programs can run in one shell. See the
// package example.
//
// Concurrency: the caller serializes the calls for one session; calls for
// different sessions can run at the same time. Call Prune before any of them.
//
// Sharing: give each program a directory of its own. Programs sharing one also
// share <dir>/live, where Prune of one removes the session directories of
// another that have no working link. Call Prune only while holding the program's
// single-instance lock, such as the one of the daemon package of this module:
// it can remove what another instance is writing.
//
// Variables: each line of an environment file, and of the launch values, is one
// variable. Names must be valid shell variable names and values must not
// contain a newline; nothing checks this. fish splits a variable whose name ends
// in PATH at colons, and once it holds several values, as one present at launch
// often does, the hook no longer changes or erases it.
//
// Durability: links and files are replaced by a rename, so a reader sees the old
// one or the new one. Nothing is synced: this state is for a runtime directory
// and is not meant to survive a reboot.
//
// The package supports Linux and macOS.
package livesocket

import (
	"crypto/rand"
	_ "embed"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync/atomic"
	"syscall"

	"bnema.dev/libnefer/mux/safedir"
	"bnema.dev/libnefer/mux/unixsock"
)

// ErrDeadAddress reports that a value is a live address leading nowhere. It
// must not be handed to any program.
var ErrDeadAddress = errors.New("live socket address leads nowhere")

// Socket names one of the stable socket addresses of a session.
type Socket uint8

const (
	// Wayland is the session's Wayland compositor address.
	Wayland Socket = iota + 1
	// SSHAgent is the session's SSH agent address.
	SSHAgent
)

const (
	liveDirName = "live"
	// maxLinkHops bounds symlink resolution, matching the kernel's ELOOP limit.
	maxLinkHops   = 40
	waylandPrefix = "wayland-"
	envFileName   = "env"
	// tempPrefix marks files and links not yet renamed into place; a process
	// that dies can leave them behind.
	tempPrefix = ".tmp-"
	// maxNameLen bounds the program name, which ends up in a file name and in
	// variable names.
	maxNameLen = 32
)

//go:embed hook.fish.tmpl
var hookTemplate string

var nameForm = regexp.MustCompile(`^[a-z][a-z0-9_]*$`)

// Sockets manages the live state of one program. Its methods follow the
// concurrency rule of the package.
type Sockets struct {
	dir  string
	root string
	// hookName is the file name of the prompt hook, and hook its content.
	hookName string
	hook     []byte
	// shellVariable hands a shell its launch values.
	shellVariable string
	// hookWritten records that this value published its own fish hook, so a
	// script left by an earlier process is never offered.
	hookWritten atomic.Bool
}

// New returns the live sockets of the program called name, rooted in dir, a
// private directory such as the one holding the program's own socket. The name
// is a lowercase letter followed by lowercase letters, digits or underscores,
// 32 bytes at most. Nothing is created before the first write.
func New(dir, name string) (*Sockets, error) {
	if len(name) > maxNameLen || !nameForm.MatchString(name) {
		return nil, fmt.Errorf("livesocket: invalid program name %q", name)
	}
	if abs, err := filepath.Abs(dir); err == nil {
		dir = abs
	}
	upper := strings.ToUpper(name)
	hook := strings.NewReplacer("@name@", name, "@NAME@", upper).Replace(hookTemplate)
	return &Sockets{
		dir:           dir,
		root:          filepath.Join(dir, liveDirName),
		hookName:      name + ".fish",
		hook:          []byte(hook),
		shellVariable: upper + "_SHELL_ENV",
	}, nil
}

// ShellEnvironmentVariable is the variable, <NAME>_SHELL_ENV, that hands a shell
// running the FishHook the values it was launched with, in the format of
// PublishEnvironment.
func (s *Sockets) ShellEnvironmentVariable() string { return s.shellVariable }

// checkSession rejects the zero key, whose directory Prune would never remove.
func checkSession(session [16]byte) error {
	if session == [16]byte{} {
		return errors.New("livesocket: zero session key")
	}
	return nil
}

func (s *Sockets) sessionDir(session [16]byte) string {
	return filepath.Join(s.root, hex.EncodeToString(session[:]))
}

func socketName(socket Socket) (string, error) {
	switch socket {
	case Wayland:
		return "wayland", nil
	case SSHAgent:
		return "ssh-agent", nil
	default:
		return "", fmt.Errorf("livesocket: unknown socket %d", socket)
	}
}

func (s *Sockets) address(session [16]byte, socket Socket) (string, error) {
	name, err := socketName(socket)
	if err != nil {
		return "", err
	}
	return filepath.Join(s.sessionDir(session), name), nil
}

// Link points the session's address for socket at value and returns that
// absolute address. A relative value is resolved against runtimeDir. A value
// that is itself a live address is resolved to its real target. When that target
// is missing behind the session's own address, an existing link is kept and its
// address returned; a live address otherwise leading nowhere, including in a
// cycle, returns ErrDeadAddress. Any other failure returns an error and no
// address.
func (s *Sockets) Link(session [16]byte, socket Socket, runtimeDir, value string) (string, error) {
	address, err := s.address(session, socket)
	if err != nil {
		return "", err
	}
	if value == "" {
		return "", errors.New("livesocket: empty target")
	}
	if !filepath.IsAbs(value) {
		if !filepath.IsAbs(runtimeDir) {
			return "", fmt.Errorf("livesocket: relative target %q without an absolute runtime directory", value)
		}
		value = filepath.Join(runtimeDir, value)
	}
	// A dead address is reported before anything else can fail: after any other
	// error the caller may hand out the raw value.
	end := s.resolve(session, filepath.Clean(value))
	keep := false
	if end.dead() {
		// The session's own link survives a missing end, never a cycle.
		if end.own && !end.cycle && checkSession(session) == nil {
			info, err := os.Lstat(address)
			keep = err == nil && info.Mode()&fs.ModeSymlink != 0
		}
		if !keep {
			return "", fmt.Errorf("livesocket: %s: %w", value, ErrDeadAddress)
		}
	}
	if err := checkSession(session); err != nil {
		return "", err
	}
	if len(address) > unixsock.MaxPathLen {
		return "", fmt.Errorf("livesocket: address %s exceeds the unix socket path limit", address)
	}
	if err := s.ensureDirs(filepath.Dir(address)); err != nil {
		return "", err
	}
	if keep {
		return address, nil
	}
	if end.target == "" {
		return "", fmt.Errorf("livesocket: cannot resolve %s", value)
	}
	target := end.target
	if current, err := os.Readlink(address); err == nil && current == target {
		return address, nil
	}
	temp := filepath.Join(filepath.Dir(address), tempPrefix+rand.Text())
	if err := os.Symlink(target, temp); err != nil {
		return "", fmt.Errorf("livesocket: creating link: %w", err)
	}
	if err := os.Rename(temp, address); err != nil {
		_ = os.Remove(temp)
		return "", fmt.Errorf("livesocket: replacing link: %w", err)
	}
	return address, nil
}

// realDir returns the directory holding path with its symlinks resolved, or as
// spelled when it does not exist.
func realDir(path string) string {
	dir := filepath.Dir(path)
	if real, err := filepath.EvalSymlinks(dir); err == nil {
		return real
	}
	return dir
}

// isLiveAddress reports whether path has the shape of an address under the live
// root. It compares directories, not spellings, so an alias of the runtime
// directory cannot make a link point at itself.
func (s *Sockets) isLiveAddress(path string) bool {
	// The spelled form also covers a live root that does not exist.
	if filepath.Dir(filepath.Dir(path)) == s.root {
		return true
	}
	root, err := os.Stat(s.root)
	if err != nil {
		return false
	}
	parent, err := os.Stat(filepath.Dir(realDir(path)))
	return err == nil && os.SameFile(root, parent)
}

// chainEnd is where a symlink chain leads.
type chainEnd struct {
	// target is the final path, empty on a cycle or a chain that cannot be used.
	target string
	// live and own report that the chain passed a live address, and one of the
	// linking session.
	live, own bool
	// cycle reports a chain that never ends, as opposed to a missing end.
	cycle bool
}

func (e chainEnd) dead() bool { return e.live && e.target == "" }

// resolve follows target's symlink chain to the path to link, which may not
// exist yet. No link ever points at an existing symlink, so one that the user
// later points back at a live address closes no loop; the price is that a
// repointed user symlink is followed only at the next Link. A target that did
// not exist and is later created as such a symlink does close one, which the
// next Link reports. A cycle, or a chain through the live root that ends
// nowhere, has no target.
func (s *Sockets) resolve(session [16]byte, target string) chainEnd {
	path := target
	var end chainEnd
	for range maxLinkHops {
		inRoot := s.isLiveAddress(path)
		if inRoot {
			end.live = true
			end.own = end.own || filepath.Base(realDir(path)) == filepath.Base(s.sessionDir(session))
		}
		info, err := os.Lstat(path)
		if err != nil {
			end.cycle = errors.Is(err, syscall.ELOOP)
			if !end.live && !end.cycle {
				end.target = path
			}
			return end
		}
		if info.Mode()&fs.ModeSymlink == 0 {
			if !inRoot {
				end.target = path
			}
			return end
		}
		next, err := os.Readlink(path)
		if err != nil {
			return end
		}
		if !filepath.IsAbs(next) {
			next = filepath.Join(realDir(path), next)
		}
		path = next
	}
	end.cycle = true
	return end
}

// PublishEnvironment atomically replaces the session's environment file with
// data, one KEY=value line per variable.
func (s *Sockets) PublishEnvironment(session [16]byte, data []byte) error {
	if err := checkSession(session); err != nil {
		return err
	}
	return s.writeFile(filepath.Join(s.sessionDir(session), envFileName), data)
}

// WriteFishHook publishes the fish prompt hook. Call it at startup;
// FishHook reports no hook until it succeeded.
func (s *Sockets) WriteFishHook() error {
	if err := s.writeFile(filepath.Join(s.root, s.hookName), s.hook); err != nil {
		return err
	}
	s.hookWritten.Store(true)
	return nil
}

// FishHook returns the fish command that installs a prompt hook following the
// session's environment file, if the hook is available. Run it in a new fish
// shell, for example with fish -C, and give that shell its launch values in
// ShellEnvironmentVariable. There is none for the zero key.
func (s *Sockets) FishHook(session [16]byte) (string, bool) {
	if checkSession(session) != nil {
		return "", false
	}
	script := filepath.Join(s.root, s.hookName)
	if info, err := os.Lstat(script); !s.hookWritten.Load() || err != nil || !info.Mode().IsRegular() {
		return "", false
	}
	env := filepath.Join(s.sessionDir(session), envFileName)
	return "source " + FishQuote(script) + " " + FishQuote(env), true
}

// FishQuote quotes value as one fish word.
func FishQuote(value string) string {
	return "'" + strings.NewReplacer(`\`, `\\`, `'`, `\'`).Replace(value) + "'"
}

func (s *Sockets) ensureDirs(dir string) error {
	dirs := []string{s.dir, s.root}
	if dir != s.root {
		dirs = append(dirs, dir)
	}
	for _, dir := range dirs {
		if err := safedir.EnsurePrivate(dir); err != nil {
			return fmt.Errorf("livesocket: securing directory: %w", err)
		}
	}
	return nil
}

// writeFile atomically replaces path, a file directly in the live root or in a
// session directory, with a 0600 file holding data.
func (s *Sockets) writeFile(path string, data []byte) (retErr error) {
	if err := s.ensureDirs(filepath.Dir(path)); err != nil {
		return err
	}
	temp, err := os.CreateTemp(filepath.Dir(path), tempPrefix+"*")
	if err != nil {
		return fmt.Errorf("livesocket: creating file: %w", err)
	}
	defer func() {
		if retErr != nil {
			_ = os.Remove(temp.Name())
		}
	}()
	_, writeErr := temp.Write(data)
	if err := errors.Join(writeErr, temp.Close()); err != nil {
		return fmt.Errorf("livesocket: writing file: %w", err)
	}
	if err := os.Rename(temp.Name(), path); err != nil {
		return fmt.Errorf("livesocket: replacing file: %w", err)
	}
	return nil
}

// Unlink removes the session's address for socket, if any.
func (s *Sockets) Unlink(session [16]byte, socket Socket) error {
	if err := checkSession(session); err != nil {
		return err
	}
	address, err := s.address(session, socket)
	if err != nil {
		return err
	}
	if err := os.Remove(address); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("livesocket: removing link: %w", err)
	}
	return nil
}

// DiscoverWayland returns the compositor socket with the lowest display number
// in runtimeDir, if there is one.
func (s *Sockets) DiscoverWayland(runtimeDir string) (string, bool, error) {
	if !filepath.IsAbs(runtimeDir) {
		return "", false, nil
	}
	entries, err := os.ReadDir(runtimeDir)
	if errors.Is(err, fs.ErrNotExist) {
		return "", false, nil
	}
	if err != nil {
		return "", false, fmt.Errorf("livesocket: reading runtime directory: %w", err)
	}
	var found string
	var lowest uint64
	for _, entry := range entries {
		suffix, ok := strings.CutPrefix(entry.Name(), waylandPrefix)
		if !ok {
			continue
		}
		// A non-numeric suffix also excludes the compositor's .lock files.
		number, err := strconv.ParseUint(suffix, 10, 32)
		if err != nil || found != "" && number >= lowest {
			continue
		}
		path := filepath.Join(runtimeDir, entry.Name())
		if info, err := os.Stat(path); err != nil || info.Mode()&fs.ModeSocket == 0 {
			continue
		}
		found, lowest = path, number
	}
	return found, found != "", nil
}

// Prune removes leftover temporary files and the session directories that hold
// nothing but dangling links, temporary files and the environment file. It
// never removes anything else and never descends through a link. Call
// it only at startup, before any link is made. The directory of an ended
// session stays at least until the next Prune, and as long as one of its links
// still works, because shells moved to another session still use its addresses.
func (s *Sockets) Prune() error {
	if info, err := os.Lstat(s.root); errors.Is(err, fs.ErrNotExist) {
		return nil
	} else if err != nil {
		return fmt.Errorf("livesocket: inspecting %s: %w", s.root, err)
	} else if !info.IsDir() {
		return fmt.Errorf("livesocket: %s is not a directory", s.root)
	}
	entries, err := os.ReadDir(s.root)
	if err != nil {
		return fmt.Errorf("livesocket: reading %s: %w", s.root, err)
	}
	var errs []error
	for _, entry := range entries {
		if isTempFile(entry) {
			if err := os.Remove(filepath.Join(s.root, entry.Name())); err != nil {
				errs = append(errs, fmt.Errorf("livesocket: pruning temporary file: %w", err))
			}
			continue
		}
		if !entry.IsDir() || !isSessionName(entry.Name()) {
			continue
		}
		errs = append(errs, pruneSession(filepath.Join(s.root, entry.Name())))
	}
	return errors.Join(errs...)
}

// isSessionName reports whether name is the directory of a session: the
// canonical spelling of a key that is not zero.
func isSessionName(name string) bool {
	var session [16]byte
	if len(name) != hex.EncodedLen(len(session)) || strings.ToLower(name) != name {
		return false
	}
	if _, err := hex.Decode(session[:], []byte(name)); err != nil {
		return false
	}
	return session != [16]byte{}
}

func isTempFile(entry fs.DirEntry) bool {
	return strings.HasPrefix(entry.Name(), tempPrefix) && entry.Type().IsRegular()
}

func pruneSession(dir string) error {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return fmt.Errorf("livesocket: reading %s: %w", dir, err)
	}
	for _, entry := range entries {
		if entry.Name() == envFileName && entry.Type().IsRegular() || isTempFile(entry) {
			continue
		}
		if entry.Type()&fs.ModeSymlink == 0 {
			return nil
		}
		if _, err := os.Stat(filepath.Join(dir, entry.Name())); !errors.Is(err, fs.ErrNotExist) {
			return nil
		}
	}
	for _, entry := range entries {
		if err := os.Remove(filepath.Join(dir, entry.Name())); err != nil {
			return fmt.Errorf("livesocket: pruning entry: %w", err)
		}
	}
	if err := os.Remove(dir); err != nil {
		return fmt.Errorf("livesocket: pruning directory: %w", err)
	}
	return nil
}
