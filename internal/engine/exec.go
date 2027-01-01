package engine

import (
	"os"
	"os/signal"
	"runtime"
	"slices"

	"github.com/Luppole/Capsule/internal/cgroup"
	"github.com/Luppole/Capsule/internal/container"
	"github.com/Luppole/Capsule/internal/sandbox"
)

// ExecOptions describes a program to run in an existing container. Empty
// fields use the container's own settings.
type ExecOptions struct {
	Args      []string
	Env       []string
	Cwd, User string
	TTY       bool
}

// Exec runs another program inside a running container and returns its exit code.
func (e *Engine) Exec(name string, opts ExecOptions, streams Streams) (int, error) {
	// See Run. The program should not outlive this command.
	runtime.LockOSThread()

	c, err := e.Containers.Get(name)
	if err != nil {
		return 0, err
	}
	if c.State.Status != container.Running {
		return 0, container.NotRunningError{Name: c.Name}
	}
	conn, err := connect(opts.TTY, streams)
	if err != nil {
		return 0, err
	}
	defer conn.close()
	signals := make(chan os.Signal, 16)
	signal.Notify(signals, forwardedSignals...)
	defer signal.Stop(signals)

	cmd, err := sandbox.Enter(c.State.PID, sandbox.Process{
		Args:         opts.Args,
		Env:          slices.Concat(c.Process.Env, opts.Env),
		Cwd:          first(opts.Cwd, c.Process.Cwd),
		User:         first(opts.User, c.Process.User),
		TTY:          opts.TTY,
		Size:         streams.size(),
		Capabilities: c.Process.Capabilities,
	}, conn.child, cgroup.Open(c.ID).Add)
	if err != nil {
		return 0, err
	}
	if err := conn.start(); err != nil {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		return 0, err
	}
	code, err := wait(cmd, signals)
	conn.finish()
	return code, err
}
