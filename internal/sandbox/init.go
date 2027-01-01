package sandbox

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"runtime"

	"golang.org/x/sys/unix"

	"github.com/Luppole/Capsule/internal/netlink"
)

// Files that launch passes to its child.
const (
	configFD  = 3
	statusFD  = 4
	selfFD    = 5
	consoleFD = 6 // Only for programs with a terminal.
)

// Dispatch takes over when this program was started as part of a sandbox.
// Otherwise it returns at once. It must be the first call in main.
func Dispatch() {
	var run func() error
	switch os.Args[0] {
	case initName:
		run = containerInit
	case enterName:
		run = enter
	case execName:
		run = enteredExec
	default:
		return
	}
	// Capabilities, seccomp filters and some namespaces belong to one thread.
	runtime.LockOSThread()
	unix.CloseOnExec(configFD)
	unix.CloseOnExec(statusFD)
	unix.CloseOnExec(selfFD)

	// On success run does not return, because another program replaces this one.
	err := run()
	report := &StartError{Code: ExitFailure, Message: "the container's program did not start"}
	if err != nil && !errors.As(err, &report) {
		report.Message = err.Error()
	}
	_ = json.NewEncoder(os.NewFile(statusFD, "status")).Encode(report)
	os.Exit(report.Code)
}

func readConfig(v any) error {
	f := os.NewFile(configFD, "config")
	defer func() { _ = f.Close() }()
	if err := json.NewDecoder(f).Decode(v); err != nil {
		return fmt.Errorf("read configuration: %w", err)
	}
	return nil
}

// containerInit runs as the first process of a new container.
func containerInit() error {
	var cfg Config
	if err := readConfig(&cfg); err != nil {
		return err
	}
	// The process joined its control group just before this, so the new
	// namespace shows that group as the root.
	if err := unix.Unshare(unix.CLONE_NEWCGROUP); err != nil {
		return fmt.Errorf("create cgroup namespace: %w", err)
	}
	if err := unix.Sethostname([]byte(cfg.Hostname)); err != nil {
		return fmt.Errorf("set hostname: %w", err)
	}
	if err := setupNetwork(cfg); err != nil {
		return err
	}
	if err := setupFilesystem(cfg); err != nil {
		return err
	}
	return execute(cfg.Process)
}

func setupNetwork(cfg Config) error {
	if cfg.HostNetwork {
		return nil
	}
	if err := netlink.SetUp("lo"); err != nil {
		return err
	}
	if cfg.Endpoint == nil {
		return nil
	}
	return cfg.Endpoint.Configure()
}
