package cli

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/Luppole/Capsule/internal/container"
	"github.com/Luppole/Capsule/internal/engine"
	"github.com/Luppole/Capsule/internal/image"
	"github.com/Luppole/Capsule/internal/network"
	"github.com/Luppole/Capsule/internal/sandbox"
	"github.com/Luppole/Capsule/internal/terminal"
)

// list is a flag that can be given more than once.
type list []string

func (l *list) String() string     { return strings.Join(*l, ",") }
func (l *list) Set(s string) error { *l = append(*l, s); return nil }

// interactiveFlags adds -i and -t, and the combined form that everyone types.
func interactiveFlags(fs *flag.FlagSet, stdin, tty *bool) {
	fs.BoolVar(stdin, "i", false, "pass your input to the program")
	fs.BoolVar(tty, "t", false, "give the program a terminal")
	both := func(s string) error {
		on, err := strconv.ParseBool(s)
		*stdin, *tty = on, on
		return err
	}
	fs.BoolFunc("it", "short for -i -t", both)
	fs.BoolFunc("ti", "short for -i -t", both)
}

func runCommand(ctx context.Context, a *app, args []string) error {
	var (
		opts                   engine.Options
		env, volumes, tmpfs    list
		ports                  list
		addCaps, dropCaps      list
		memory, entrypoint     string
		detach, entrypointUsed bool
	)
	fs := flagSet("run")
	interactiveFlags(fs, &opts.OpenStdin, &opts.TTY)
	fs.BoolVar(&detach, "d", false, "run in the background and print the container's ID")
	fs.BoolVar(&opts.AutoRemove, "rm", false, "delete the container when it exits")
	fs.BoolVar(&opts.ReadOnlyRoot, "read-only", false, "make the container's root filesystem read-only")
	fs.StringVar(&opts.Name, "name", "", "container `name`")
	fs.StringVar(&opts.Hostname, "hostname", "", "`name` that the container sees as its own")
	fs.StringVar(&opts.Cwd, "w", "", "working `directory`")
	fs.StringVar(&opts.User, "u", "", "run as this `user[:group]`")
	fs.StringVar(&opts.Network, "network", container.NetworkBridge, "network `mode`: bridge, none or host")
	fs.StringVar(&entrypoint, "entrypoint", "", "`program` to use instead of the image's entry point")
	fs.StringVar(&memory, "memory", "", "memory limit, such as 512m or 2g")
	fs.Float64Var(&opts.Limits.CPUs, "cpus", 0, "CPU limit, such as 1.5")
	fs.Int64Var(&opts.Limits.Pids, "pids-limit", 0, "maximum `number` of processes")
	fs.Var(&env, "e", "set a `NAME=value`, or copy NAME from your environment")
	fs.Var(&volumes, "v", "make a host path visible, as `host:container[:ro]`")
	fs.Var(&ports, "p", "publish a port, as `host:container`")
	fs.Var(&tmpfs, "tmpfs", "mount an empty in-memory filesystem at this `path`")
	fs.Var(&addCaps, "cap-add", "add a Linux `capability`, or ALL")
	fs.Var(&dropCaps, "cap-drop", "remove a Linux `capability`, or ALL")
	if err := parse(fs, args, 1, -1); err != nil {
		return err
	}
	fs.Visit(func(f *flag.Flag) { entrypointUsed = entrypointUsed || f.Name == "entrypoint" })

	opts.Image, opts.Args = fs.Arg(0), fs.Args()[1:]
	opts.Env = expandEnv(env)
	opts.AddCaps, opts.DropCaps = addCaps, dropCaps
	if entrypointUsed {
		opts.Entrypoint = &entrypoint
	}
	var err error
	if opts.Limits.Memory, err = parseSize(memory); err != nil {
		return err
	}
	if opts.Limits.CPUs < 0 || opts.Limits.Pids < 0 {
		return errors.New("limits cannot be negative")
	}
	if !slices.Contains([]string{container.NetworkBridge, container.NetworkNone, container.NetworkHost}, opts.Network) {
		return fmt.Errorf("unknown network mode %q. Use bridge, none or host", opts.Network)
	}
	if len(ports) > 0 && opts.Network != container.NetworkBridge {
		return fmt.Errorf("-p does not work with --network %s", opts.Network)
	}
	for _, p := range ports {
		port, err := network.ParsePort(p)
		if err != nil {
			return err
		}
		opts.Ports = append(opts.Ports, port)
	}
	for _, v := range volumes {
		m, err := parseVolume(v)
		if err != nil {
			return err
		}
		opts.Mounts = append(opts.Mounts, m)
	}
	for _, target := range tmpfs {
		opts.Mounts = append(opts.Mounts, sandbox.Mount{Target: target, Tmpfs: true})
	}
	if detach {
		opts.OpenStdin = false
	}
	streams, err := terminalStreams(opts.OpenStdin, opts.TTY)
	if err != nil {
		return err
	}

	c, err := a.engine.Create(opts)
	if errors.Is(err, image.ErrNotFound) {
		if err = a.pull(ctx, opts.Image); err != nil {
			return err
		}
		c, err = a.engine.Create(opts)
	}
	if err != nil {
		return err
	}
	if detach {
		if err := a.engine.StartDetached(c); err != nil {
			return err
		}
		fmt.Println(c.ID)
		return nil
	}
	code, err := a.engine.Run(c, streams, nil)
	return exitWith(code, err)
}

func manageCommand(_ context.Context, a *app, args []string) error {
	if len(args) != 1 {
		return errUsage
	}
	code, err := a.engine.Manage(args[0])
	return exitWith(code, err)
}

func exitWith(code int, err error) error {
	if err == nil && code != 0 {
		return exitError{code}
	}
	return err
}

// terminalStreams connects a program to the user's own input and output.
func terminalStreams(stdin, tty bool) (engine.Streams, error) {
	s := engine.Streams{Out: os.Stdout, Err: os.Stderr}
	if stdin {
		s.In = os.Stdin
	}
	if stdin && tty {
		if !terminal.Is(os.Stdin) {
			return s, errors.New("your input is not a terminal, so use -i without -t")
		}
		s.Terminal = os.Stdin
	}
	return s, nil
}

func expandEnv(vars []string) []string {
	var env []string
	for _, v := range vars {
		if strings.Contains(v, "=") {
			env = append(env, v)
		} else if value, ok := os.LookupEnv(v); ok {
			env = append(env, v+"="+value)
		}
	}
	return env
}

func parseVolume(s string) (sandbox.Mount, error) {
	parts := strings.Split(s, ":")
	if len(parts) < 2 || len(parts) > 3 || parts[0] == "" || !strings.HasPrefix(parts[1], "/") ||
		(len(parts) == 3 && parts[2] != "ro" && parts[2] != "rw") {
		return sandbox.Mount{}, fmt.Errorf("invalid volume %q. Use host:container or host:container:ro", s)
	}
	source, err := filepath.Abs(parts[0])
	if err != nil {
		return sandbox.Mount{}, err
	}
	if _, err := os.Stat(source); err != nil {
		return sandbox.Mount{}, fmt.Errorf("volume source: %w", err)
	}
	return sandbox.Mount{Source: source, Target: parts[1], ReadOnly: len(parts) == 3 && parts[2] == "ro"}, nil
}

// parseSize reads sizes such as "512m". Like Docker, it counts in powers of 1024.
func parseSize(s string) (int64, error) {
	if s == "" {
		return 0, nil
	}
	number, unit := strings.TrimSuffix(strings.ToLower(s), "b"), int64(1)
	if number != "" {
		if i := strings.IndexByte("kmgt", number[len(number)-1]); i >= 0 {
			number, unit = number[:len(number)-1], int64(1)<<(10*(i+1))
		}
	}
	value, err := strconv.ParseFloat(number, 64)
	if err != nil || !(value > 0 && value*float64(unit) < 1<<62) {
		return 0, fmt.Errorf("invalid size %q. Use a number and a unit, such as 512m", s)
	}
	return int64(value * float64(unit)), nil
}
