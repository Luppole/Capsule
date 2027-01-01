package sandbox

import (
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"unsafe"

	"golang.org/x/sys/unix"

	"github.com/Luppole/Capsule/internal/terminal"
)

const defaultPath = "/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin"

// execute gives up every privilege that the container should not have, and
// then replaces this process with the user's program. It returns only if that
// fails.
func execute(p Process) error {
	id, err := lookupUser(p.User, "/etc/passwd", "/etc/group")
	if err != nil {
		return err
	}
	env := withDefaults(p.Env, "PATH="+defaultPath, "HOME="+id.home)
	if p.TTY {
		env = withDefaults(env, "TERM=xterm")
	}
	if p.Cwd == "" {
		p.Cwd = "/"
	}
	if err := os.MkdirAll(p.Cwd, 0o755); err != nil {
		return fmt.Errorf("create working directory: %w", err)
	}
	if err := os.Chdir(p.Cwd); err != nil {
		return fmt.Errorf("enter working directory: %w", err)
	}
	if p.TTY {
		if err := openTerminal(p.Size); err != nil {
			return err
		}
	}
	if err := giveOutputTo(id); err != nil {
		return err
	}
	// Any file left open could be a way out of the container.
	if err := unix.CloseRange(3, math.MaxInt32, unix.CLOSE_RANGE_CLOEXEC); err != nil {
		return fmt.Errorf("close files: %w", err)
	}

	if err := limitCapabilities(p.Capabilities); err != nil {
		return err
	}
	if err := switchUser(id); err != nil {
		return err
	}
	if id.uid == 0 {
		// For any other user, the kernel has just cleared all of them.
		if err := setCapabilities(p.Capabilities); err != nil {
			return err
		}
	}
	// Changing user cancels this, so it has to be set again.
	if err := unix.Prctl(unix.PR_SET_PDEATHSIG, uintptr(unix.SIGKILL), 0, 0, 0); err != nil {
		return err
	}
	// From here on, setuid programs cannot raise privileges.
	if err := unix.Prctl(unix.PR_SET_NO_NEW_PRIVS, 1, 0, 0, 0); err != nil {
		return err
	}
	// The search runs as the container's user, who may not see every directory.
	program, err := findProgram(p.Args[0], env)
	if err != nil {
		return err
	}
	if err := applySeccomp(p.Capabilities); err != nil {
		return err
	}
	err = unix.Exec(program, p.Args, env)
	return &StartError{Code: ExitNotExecutable, Message: fmt.Sprintf("cannot run %q: %v", p.Args[0], err)}
}

// openTerminal creates a terminal inside the container, so that its name in
// /dev/pts means something there, and makes it this process's own.
func openTerminal(size terminal.Size) error {
	master, slave, err := terminal.Open("/dev/pts")
	if err != nil {
		return err
	}
	if size.Rows > 0 && size.Cols > 0 {
		if err := terminal.SetSize(slave, size); err != nil {
			return fmt.Errorf("set terminal size: %w", err)
		}
	}
	for fd := range 3 {
		if err := unix.Dup3(int(slave.Fd()), fd, 0); err != nil {
			return err
		}
	}
	if err := unix.IoctlSetInt(0, unix.TIOCSCTTY, 0); err != nil {
		return fmt.Errorf("take over the terminal: %w", err)
	}
	return terminal.Send(os.NewFile(consoleFD, "console"), master)
}

// switchUser changes the current thread only, which is enough because exec
// discards the others.
func switchUser(id identity) error {
	groups := make([]uint32, 0, len(id.groups)+1)
	groups = append(groups, uint32(id.gid))
	for _, gid := range id.groups {
		groups = append(groups, uint32(gid))
	}
	slices.Sort(groups)
	groups = slices.Compact(groups)
	uid, gid := uintptr(id.uid), uintptr(id.gid)
	if _, _, errno := unix.RawSyscall(unix.SYS_SETGROUPS, uintptr(len(groups)), uintptr(unsafe.Pointer(&groups[0])), 0); errno != 0 {
		return fmt.Errorf("set groups: %w", errno)
	}
	if _, _, errno := unix.RawSyscall(unix.SYS_SETRESGID, gid, gid, gid); errno != 0 {
		return fmt.Errorf("set group: %w", errno)
	}
	if _, _, errno := unix.RawSyscall(unix.SYS_SETRESUID, uid, uid, uid); errno != 0 {
		return fmt.Errorf("set user: %w", errno)
	}
	return nil
}

// giveOutputTo lets a program that is not root open /dev/stdout by name, which
// many servers do to write their logs.
func giveOutputTo(id identity) error {
	if id.uid == 0 {
		return nil
	}
	var null unix.Stat_t
	if err := unix.Stat("/dev/null", &null); err != nil {
		return err
	}
	for fd := range 3 {
		var st unix.Stat_t
		if err := unix.Fstat(fd, &st); err != nil {
			return err
		}
		if st.Mode&unix.S_IFMT == unix.S_IFCHR && st.Rdev == null.Rdev {
			continue
		}
		if err := unix.Fchown(fd, id.uid, int(st.Gid)); err != nil && !errors.Is(err, unix.EPERM) && !errors.Is(err, unix.EROFS) {
			return fmt.Errorf("change owner of output: %w", err)
		}
	}
	return nil
}

func withDefaults(env []string, defaults ...string) []string {
	env = slices.Clone(env)
	for _, entry := range defaults {
		name, _, _ := strings.Cut(entry, "=")
		if _, ok := lookupEnv(env, name); !ok {
			env = append(env, entry)
		}
	}
	return env
}

func lookupEnv(env []string, name string) (string, bool) {
	for _, entry := range slices.Backward(env) {
		if value, ok := strings.CutPrefix(entry, name+"="); ok {
			return value, true
		}
	}
	return "", false
}

// findProgram searches the container's PATH the way a shell would.
func findProgram(name string, env []string) (string, error) {
	if strings.Contains(name, "/") {
		if err := executable(name); err != nil {
			return "", startError(name, err)
		}
		return name, nil
	}
	path, _ := lookupEnv(env, "PATH")
	failure := unix.ENOENT
	for _, dir := range filepath.SplitList(path) {
		if dir == "" {
			dir = "."
		}
		candidate := filepath.Join(dir, name)
		err := executable(candidate)
		if err == nil {
			return candidate, nil
		}
		if errors.Is(err, unix.EACCES) {
			failure = unix.EACCES
		}
	}
	return "", startError(name, failure)
}

func executable(name string) error {
	info, err := os.Stat(name)
	if err != nil {
		return err
	}
	if info.IsDir() {
		return unix.EACCES
	}
	return unix.Faccessat(unix.AT_FDCWD, name, unix.X_OK, unix.AT_EACCESS)
}

func startError(name string, err error) error {
	if errors.Is(err, unix.ENOENT) || errors.Is(err, unix.ENOTDIR) {
		return &StartError{Code: ExitNotFound, Message: fmt.Sprintf("program %q was not found in the container", name)}
	}
	return &StartError{Code: ExitNotExecutable, Message: fmt.Sprintf("cannot run %q: %v", name, err)}
}
