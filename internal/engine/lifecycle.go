package engine

import (
	"errors"
	"fmt"
	"io/fs"
	"strconv"
	"strings"
	"time"

	"golang.org/x/sys/unix"

	"github.com/Luppole/Capsule/internal/cgroup"
	"github.com/Luppole/Capsule/internal/container"
)

// killTimeout is how long the kernel and a container's manager get to clean up.
const killTimeout = 10 * time.Second

// Stop asks a container to exit, and kills it if it has not done so in time.
// Stopping a container that is not running does nothing.
func (e *Engine) Stop(name string, timeout time.Duration) error {
	c, err := e.Containers.Get(name)
	if err != nil {
		return err
	}
	stopSignal := unix.SIGTERM
	if c.StopSignal != "" {
		if stopSignal, err = ParseSignal(c.StopSignal); err != nil {
			return err
		}
	}
	err = e.signal(c, stopSignal)
	if errors.As(err, &container.NotRunningError{}) {
		return nil
	}
	if err != nil {
		return err
	}
	if e.waitForExit(c, timeout) {
		return nil
	}
	return e.kill(c)
}

// Signal sends a signal to a container's first process.
func (e *Engine) Signal(name string, sig unix.Signal) error {
	c, err := e.Containers.Get(name)
	if err != nil {
		return err
	}
	return e.signal(c, sig)
}

// Remove deletes a container. With force, it first kills a running one.
func (e *Engine) Remove(name string, force bool) error {
	c, err := e.Containers.Get(name)
	if err != nil {
		return err
	}
	if c.State.Status == container.Running {
		if !force {
			return fmt.Errorf("container %s is running. Stop it first, or use -f", c.Name)
		}
		if err := e.kill(c); err != nil {
			return err
		}
	}
	release, err := e.Containers.Claim(c.ID)
	if errors.Is(err, fs.ErrNotExist) {
		return nil // It was started with --rm, so its manager has removed it.
	}
	if err != nil {
		return err
	}
	defer release()
	// This is only left behind if the container's manager was killed.
	if err := cgroup.Open(c.ID).Delete(); err != nil {
		return err
	}
	return e.Containers.Remove(c.ID)
}

func (e *Engine) kill(c container.Info) error {
	err := e.signal(c, unix.SIGKILL)
	if err != nil && !errors.As(err, &container.NotRunningError{}) {
		return err
	}
	if !e.waitForExit(c, killTimeout) {
		return fmt.Errorf("container %s did not stop", c.Name)
	}
	return nil
}

func (e *Engine) signal(c container.Info, sig unix.Signal) error {
	if c.State.Status != container.Running {
		return container.NotRunningError{Name: c.Name}
	}
	// Linux reuses process IDs. The descriptor stays with one process, so
	// checking the state after opening it proves that it is the right one.
	pidfd, err := unix.PidfdOpen(c.State.PID, 0)
	if errors.Is(err, unix.ESRCH) {
		return container.NotRunningError{Name: c.Name}
	}
	if err != nil {
		return err
	}
	defer func() { _ = unix.Close(pidfd) }()
	now, err := e.Containers.Get(c.ID)
	if errors.Is(err, container.ErrNotFound) || (err == nil && now.State.PID != c.State.PID) {
		return container.NotRunningError{Name: c.Name}
	}
	if err != nil {
		return err
	}
	err = unix.PidfdSendSignal(pidfd, sig, nil, 0)
	if errors.Is(err, unix.ESRCH) {
		return container.NotRunningError{Name: c.Name}
	}
	return err
}

// waitForExit waits until the container's manager has finished cleaning up.
func (e *Engine) waitForExit(c container.Info, timeout time.Duration) bool {
	for deadline := time.Now().Add(timeout); ; time.Sleep(20 * time.Millisecond) {
		release, err := e.Containers.Claim(c.ID)
		if err == nil {
			release()
			return true
		}
		if errors.Is(err, fs.ErrNotExist) {
			return true
		}
		if time.Now().After(deadline) {
			return false
		}
	}
}

// ParseSignal reads a signal's name, with or without "SIG", or its number.
func ParseSignal(s string) (unix.Signal, error) {
	if n, err := strconv.Atoi(s); err == nil && n > 0 && n <= 64 {
		return unix.Signal(n), nil
	}
	name := strings.ToUpper(s)
	if !strings.HasPrefix(name, "SIG") {
		name = "SIG" + name
	}
	if sig := unix.SignalNum(name); sig != 0 {
		return sig, nil
	}
	return 0, fmt.Errorf("unknown signal %q", s)
}
