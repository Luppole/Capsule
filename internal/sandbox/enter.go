package sandbox

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"syscall"

	"golang.org/x/sys/unix"
)

type enterConfig struct {
	PID     int     `json:"pid"`
	Process Process `json:"process"`
}

const containerNamespaces = unix.CLONE_NEWNS | unix.CLONE_NEWPID | unix.CLONE_NEWUTS |
	unix.CLONE_NEWIPC | unix.CLONE_NEWNET | unix.CLONE_NEWCGROUP

// enter joins a running container's namespaces. A process cannot change its
// own PID namespace, only that of its children, so the user's program runs in
// a child while this process stays to pass on signals and the exit code.
func enter() error {
	var cfg enterConfig
	if err := readConfig(&cfg); err != nil {
		return err
	}
	// Threads share their working directory, and the kernel refuses to change
	// the mount namespace while they do.
	if err := unix.Unshare(unix.CLONE_FS); err != nil {
		return err
	}
	pidfd, err := unix.PidfdOpen(cfg.PID, 0)
	if err != nil {
		return fmt.Errorf("find the container: %w", err)
	}
	if err := unix.Setns(pidfd, containerNamespaces); err != nil {
		return fmt.Errorf("join the container: %w", err)
	}
	_ = unix.Close(pidfd)

	configR, configW, err := os.Pipe()
	if err != nil {
		return err
	}
	cmd := &exec.Cmd{
		// The host's files are out of reach now, so the program comes from the
		// copy in memory, which the child inherits under the same number.
		Path:       fmt.Sprintf("/proc/self/fd/%d", selfFD),
		Args:       []string{execName},
		Env:        []string{},
		Stdin:      os.Stdin,
		Stdout:     os.Stdout,
		Stderr:     os.Stderr,
		ExtraFiles: []*os.File{configR, os.NewFile(statusFD, "status"), os.NewFile(selfFD, "self")},
		// Pdeathsig does not work here. Go checks the parent's process ID after
		// the fork, and a parent outside the namespace looks like a dead one.
		// The child asks for the signal itself, in execute.
		SysProcAttr: &syscall.SysProcAttr{Setsid: true},
	}
	if cfg.Process.TTY {
		cmd.ExtraFiles = append(cmd.ExtraFiles, os.NewFile(consoleFD, "console"))
	}
	signals := make(chan os.Signal, 16)
	signal.Notify(signals, unix.SIGINT, unix.SIGTERM, unix.SIGHUP, unix.SIGQUIT, unix.SIGUSR1, unix.SIGUSR2)
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("start in the container: %w", err)
	}
	go func() {
		for s := range signals {
			_ = cmd.Process.Signal(s)
		}
	}()
	_ = configR.Close()
	if err := json.NewEncoder(configW).Encode(cfg.Process); err != nil {
		return err
	}
	_ = configW.Close()
	// From here on the child reports problems, or closes the pipe on success.
	_ = unix.Close(statusFD)
	if cfg.Process.TTY {
		_ = unix.Close(consoleFD)
	}
	// Only the child may hold the output open, or readers would wait for both.
	for fd := range 3 {
		_ = unix.Close(fd)
	}
	err = cmd.Wait()
	if exit := new(exec.ExitError); err != nil && !errors.As(err, &exit) {
		os.Exit(ExitFailure)
	}
	os.Exit(ExitCode(cmd.ProcessState))
	return nil
}

// enteredExec is the child that enter starts inside the container.
func enteredExec() error {
	var process Process
	if err := readConfig(&process); err != nil {
		return err
	}
	return execute(process)
}

// ExitCode returns the code that a shell would report, which for a process
// killed by a signal is 128 plus the signal's number.
func ExitCode(state *os.ProcessState) int {
	if status, ok := state.Sys().(syscall.WaitStatus); ok && status.Signaled() {
		return 128 + int(status.Signal())
	}
	return state.ExitCode()
}
