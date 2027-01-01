package engine

import (
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"runtime"
	"syscall"
	"time"

	"golang.org/x/sys/unix"

	"github.com/Luppole/Capsule/internal/cgroup"
	"github.com/Luppole/Capsule/internal/container"
	"github.com/Luppole/Capsule/internal/overlay"
	"github.com/Luppole/Capsule/internal/sandbox"
)

// forceAfter is how many times a user has to press Ctrl+C before a container
// that ignores it is killed.
const forceAfter = 3

var forwardedSignals = []os.Signal{unix.SIGINT, unix.SIGTERM, unix.SIGHUP, unix.SIGQUIT, unix.SIGUSR1, unix.SIGUSR2}

// Run starts a container, manages it until it exits, and returns its exit
// code. It calls started, if given, once the program is running.
func (e *Engine) Run(c container.Container, streams Streams, started func()) (code int, err error) {
	// The kernel kills the container when the thread that created it ends, so
	// this thread must not be reused. See sandbox.Start.
	runtime.LockOSThread()

	release, err := e.Containers.Claim(c.ID)
	if err != nil {
		return 0, err
	}
	defer release()
	if c.AutoRemove {
		defer func() { err = errors.Join(err, e.Containers.Remove(c.ID)) }()
	}

	state := container.State{Status: container.Running, StartedAt: time.Now()}
	code, err = e.manage(c, streams, func(pid int) error {
		state.PID = pid
		if err := e.Containers.SetState(c.ID, state); err != nil {
			return err
		}
		if started != nil {
			started()
		}
		return nil
	}, &state)

	state.Status, state.PID, state.FinishedAt, state.ExitCode = container.Exited, 0, time.Now(), code
	if err != nil {
		state.Error, state.ExitCode = err.Error(), sandbox.ExitFailure
		if startErr := new(sandbox.StartError); errors.As(err, &startErr) {
			state.ExitCode = startErr.Code
		}
	}
	return state.ExitCode, errors.Join(err, e.Containers.SetState(c.ID, state))
}

func (e *Engine) manage(c container.Container, streams Streams, running func(pid int) error, state *container.State) (int, error) {
	log, err := openLog(e.Containers.Path(c.ID, "log"))
	if err != nil {
		return 0, err
	}
	defer func() { _ = log.Close() }()
	stdout, stderr := log.stream("stdout"), log.stream("stderr")
	streams.Out, streams.Err = tee(stdout, streams.Out), tee(stderr, streams.Err)
	if !c.OpenStdin {
		streams.In = nil
	}
	c.Process.Size = streams.size()
	conn, err := connect(c.Process.TTY, streams)
	if err != nil {
		return 0, err
	}
	defer conn.close()

	group, err := cgroup.Create(c.ID, c.Limits)
	if err != nil {
		return 0, err
	}
	defer func() { _ = group.Delete() }()

	// Catching signals first means that none can end this process while the
	// container is half started.
	signals := make(chan os.Signal, 16)
	signal.Notify(signals, forwardedSignals...)
	defer signal.Stop(signals)

	cmd, err := sandbox.Start(e.sandboxConfig(c), conn.child, group.Add)
	if err != nil {
		return 0, err
	}
	if err := errors.Join(conn.start(), running(cmd.Process.Pid)); err != nil {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		return 0, err
	}
	code, err := wait(cmd, signals)
	conn.finish()
	stdout.flush()
	stderr.flush()
	state.OOMKilled = group.OOMKills() > 0
	return code, err
}

func (e *Engine) sandboxConfig(c container.Container) sandbox.Config {
	return sandbox.Config{
		Process:  c.Process,
		Hostname: c.Hostname,
		RootFS: overlay.FS{
			LayersDir: e.Images.LayersDir(),
			Layers:    c.Layers,
			Upper:     e.Containers.Path(c.ID, "upper"),
			Work:      e.Containers.Path(c.ID, "work"),
			Target:    e.Containers.Path(c.ID, "rootfs"),
		},
		ReadOnlyRoot: c.ReadOnlyRoot,
		Mounts:       c.Mounts,
		HostNetwork:  c.Network == container.NetworkHost,
	}
}

// wait passes signals to a program until it exits.
func wait(cmd *exec.Cmd, signals <-chan os.Signal) (int, error) {
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	interrupts := 0
	for {
		select {
		case s := <-signals:
			if s == unix.SIGINT || s == unix.SIGTERM {
				interrupts++
			}
			if interrupts >= forceAfter {
				s = unix.SIGKILL
			}
			_ = cmd.Process.Signal(s)
		case err := <-done:
			if exit := new(exec.ExitError); err != nil && !errors.As(err, &exit) {
				return 0, err
			}
			return sandbox.ExitCode(cmd.ProcessState), nil
		}
	}
}

// StartDetached runs a container in the background. It returns once the
// program is running, or with the reason that it is not.
func (e *Engine) StartDetached(c container.Container) error {
	statusR, statusW, err := os.Pipe()
	if err != nil {
		return err
	}
	defer func() { _ = statusR.Close() }()
	cmd := exec.Command("/proc/self/exe", ManagerCommand, c.ID)
	cmd.Args[0] = "capsule"
	cmd.ExtraFiles = []*os.File{statusW}
	// A new session keeps the manager alive when the user's terminal closes.
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	cmd.Dir = "/"
	err = cmd.Start()
	_ = statusW.Close()
	if err != nil {
		return err
	}
	message, err := io.ReadAll(statusR)
	if err != nil {
		return err
	}
	if len(message) == 0 {
		return cmd.Process.Release()
	}
	_ = cmd.Wait()
	return &sandbox.StartError{Code: cmd.ProcessState.ExitCode(), Message: string(message)}
}

// ManagerCommand is the hidden command that StartDetached runs.
const ManagerCommand = "manage-container"

// Manage runs in the background process and reports back through a pipe.
func (e *Engine) Manage(name string) (int, error) {
	status := os.NewFile(3, "status")
	if status == nil {
		return 0, errors.New("this command is for internal use")
	}
	unix.CloseOnExec(3)
	c, err := e.Containers.Get(name)
	if err != nil {
		return 0, err
	}
	code, err := e.Run(c.Container, Streams{}, func() { _ = status.Close() })
	if err != nil {
		_, _ = fmt.Fprint(status, err)
		_ = status.Close()
	}
	return code, err
}

func tee(first, second io.Writer) io.Writer {
	if second == nil {
		return first
	}
	return io.MultiWriter(first, second)
}
