// Package sandbox starts processes that are isolated from the host.
//
// Go cannot run code between fork and exec, so the work happens in two steps.
// Start runs this same program again inside new namespaces. That copy, in
// init.go, builds the container from within and then replaces itself with the
// user's program.
package sandbox

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"syscall"

	"golang.org/x/sys/unix"

	"github.com/Luppole/Capsule/internal/network"
	"github.com/Luppole/Capsule/internal/overlay"
	"github.com/Luppole/Capsule/internal/terminal"
)

// Names that tell the program which part of the sandbox it should act as.
const (
	initName  = "capsule-init"
	enterName = "capsule-enter"
	execName  = "capsule-exec"
)

// Exit codes that shells use when a program cannot start.
const (
	ExitFailure       = 125
	ExitNotExecutable = 126
	ExitNotFound      = 127
)

// Process describes the program to run.
type Process struct {
	Args         []string `json:"args"`
	Env          []string `json:"env"`
	Cwd          string   `json:"cwd"`
	User         string   `json:"user"`
	TTY          bool     `json:"tty"`
	Capabilities []string `json:"capabilities"`

	// Size is the terminal's first size, if there is a terminal.
	Size terminal.Size `json:"size,omitzero"`
}

// Mount makes a host file or directory, or a temporary filesystem, visible.
type Mount struct {
	Source   string `json:"source,omitempty"`
	Target   string `json:"target"`
	ReadOnly bool   `json:"readOnly,omitempty"`
	Tmpfs    bool   `json:"tmpfs,omitempty"`
}

// Config describes a container to start.
type Config struct {
	Process      Process    `json:"process"`
	Hostname     string     `json:"hostname"`
	RootFS       overlay.FS `json:"rootfs"`
	ReadOnlyRoot bool       `json:"readOnlyRoot"`
	Mounts       []Mount    `json:"mounts"`
	HostNetwork  bool       `json:"hostNetwork"`
	// Endpoint is nil for a container with no network.
	Endpoint *network.Endpoint `json:"endpoint,omitempty"`
}

// StartError explains why a container's program did not start.
type StartError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

func (e *StartError) Error() string { return e.Message }

// Stdio holds the files that become the program's input and output. A program
// with a terminal uses that instead, and sends the other side of the terminal
// over the Console socket.
type Stdio struct{ In, Out, Err, Console *os.File }

// Start launches a container. Once the new namespaces exist, and before
// anything runs in them, it calls prepare with the container's process ID so
// that the caller can apply limits and connect a network.
//
// The caller must keep its goroutine locked to its thread until the container
// exits, because the kernel kills the container when that thread ends.
func Start(cfg Config, stdio Stdio, prepare func(pid int) error) (*exec.Cmd, error) {
	flags := uintptr(unix.CLONE_NEWNS | unix.CLONE_NEWPID | unix.CLONE_NEWUTS | unix.CLONE_NEWIPC)
	if !cfg.HostNetwork {
		flags |= unix.CLONE_NEWNET
	}
	attr := &syscall.SysProcAttr{
		Cloneflags: flags,
		Setsid:     true,
		Pdeathsig:  unix.SIGKILL,
	}
	return launch(initName, cfg, stdio, attr, prepare)
}

// Enter runs another program inside a running container. The pid is the
// container's first process, and prepare works as it does in Start.
func Enter(pid int, process Process, stdio Stdio, prepare func(pid int) error) (*exec.Cmd, error) {
	if dynamic {
		// Part of this runs among the container's files before it gives up its
		// privileges. It must not load a C library that the container provides.
		return nil, errors.New("this copy of capsule cannot enter containers. Build it again with CGO_ENABLED=0")
	}
	attr := &syscall.SysProcAttr{Setsid: true, Pdeathsig: unix.SIGKILL}
	return launch(enterName, enterConfig{PID: pid, Process: process}, stdio, attr, prepare)
}

// launch runs this program under another name, hands it a configuration, and
// waits until the user's program has replaced it.
func launch(name string, config any, stdio Stdio, attr *syscall.SysProcAttr, prepare func(pid int) error) (*exec.Cmd, error) {
	self, err := sealedSelf()
	if err != nil {
		return nil, fmt.Errorf("copy capsule into memory: %w", err)
	}
	defer func() { _ = self.Close() }()
	configR, configW, err := os.Pipe()
	if err != nil {
		return nil, err
	}
	defer func() { _ = configW.Close() }()
	statusR, statusW, err := os.Pipe()
	if err != nil {
		_ = configR.Close()
		return nil, err
	}
	defer func() { _ = statusR.Close() }()

	cmd := &exec.Cmd{
		// The number in /proc/self would name the child's own, not yet
		// inherited, files. The parent's entry works in both.
		Path:        fmt.Sprintf("/proc/%d/fd/%d", os.Getpid(), self.Fd()),
		Args:        []string{name},
		Env:         []string{},
		Stdin:       stdio.In,
		Stdout:      stdio.Out,
		Stderr:      stdio.Err,
		ExtraFiles:  []*os.File{configR, statusW, self},
		SysProcAttr: attr,
	}
	if stdio.Console != nil {
		cmd.ExtraFiles = append(cmd.ExtraFiles, stdio.Console)
	}
	err = cmd.Start()
	_ = configR.Close()
	_ = statusW.Close()
	if err != nil {
		return nil, fmt.Errorf("create namespaces: %w", err)
	}

	fail := func(err error) (*exec.Cmd, error) {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		return nil, err
	}
	if prepare != nil {
		if err := prepare(cmd.Process.Pid); err != nil {
			return fail(err)
		}
	}
	// The child waits for its configuration, so it starts only from here.
	if err := json.NewEncoder(configW).Encode(config); err != nil {
		return fail(fmt.Errorf("send configuration: %w", err))
	}
	_ = configW.Close()

	// A successful exec closes the status pipe without writing to it.
	status, err := io.ReadAll(statusR)
	if err != nil {
		return fail(err)
	}
	if len(status) > 0 {
		startErr := &StartError{Code: ExitFailure}
		if err := json.Unmarshal(status, startErr); err != nil {
			return fail(err)
		}
		return fail(startErr)
	}
	return cmd, nil
}

// sealedSelf copies the running program into memory that nobody can modify.
// Containers then never hold a reference to the real file, which a malicious
// one could otherwise overwrite through /proc (CVE-2019-5736).
func sealedSelf() (*os.File, error) {
	exe, err := os.Open("/proc/self/exe")
	if err != nil {
		return nil, err
	}
	defer func() { _ = exe.Close() }()
	const flags = unix.MFD_CLOEXEC | unix.MFD_ALLOW_SEALING
	fd, err := unix.MemfdCreate("capsule", flags|unix.MFD_EXEC)
	if errors.Is(err, unix.EINVAL) {
		// Kernels before 6.3 do not know MFD_EXEC.
		fd, err = unix.MemfdCreate("capsule", flags)
	}
	if err != nil {
		return nil, err
	}
	f := os.NewFile(uintptr(fd), "capsule")
	if _, err := io.Copy(f, exe); err != nil {
		_ = f.Close()
		return nil, err
	}
	seals := unix.F_SEAL_WRITE | unix.F_SEAL_SHRINK | unix.F_SEAL_GROW | unix.F_SEAL_SEAL
	if _, err := unix.FcntlInt(f.Fd(), unix.F_ADD_SEALS, seals); err != nil {
		_ = f.Close()
		return nil, err
	}
	return f, nil
}
