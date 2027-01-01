// Package cli implements the capsule command line.
package cli

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"maps"
	"os"
	"os/signal"
	"path/filepath"
	"slices"
	"strings"
	"text/tabwriter"

	"golang.org/x/sys/unix"

	"github.com/Luppole/Capsule/internal/engine"
	"github.com/Luppole/Capsule/internal/sandbox"
)

const defaultRoot = "/var/lib/capsule"

// Version is set at build time.
var Version = "dev"

// command is one subcommand, such as "pull". Help leaves out any that have no summary.
type command struct {
	usage   string
	summary string
	run     func(ctx context.Context, a *app, args []string) error
}

// app holds what every command needs.
type app struct {
	engine *engine.Engine
}

// exitError carries a container's exit code through to the shell.
type exitError struct{ code int }

func (e exitError) Error() string { return fmt.Sprintf("exit status %d", e.code) }

// errUsage reports that the flag package has already printed the problem.
var errUsage = errors.New("usage")

// Main runs the command line and returns the exit code.
func Main(args []string) int {
	if len(args) == 0 || slices.Contains([]string{"help", "-h", "--help"}, args[0]) {
		printHelp(os.Stdout)
		return 0
	}
	if args[0] == "version" || args[0] == "--version" {
		fmt.Println("capsule", Version)
		return 0
	}
	cmd, ok := commands()[args[0]]
	if !ok {
		fmt.Fprintf(os.Stderr, "capsule: unknown command %q. Run \"capsule help\" to list them.\n", args[0])
		return 2
	}

	// Directories that containers see must stay readable for all of their users.
	unix.Umask(0o022)
	ctx, stop := signal.NotifyContext(context.Background(), unix.SIGINT, unix.SIGTERM)
	defer stop()
	a, err := newApp()
	if err == nil {
		err = cmd.run(ctx, a, args[1:])
	}
	var exit exitError
	switch {
	case err == nil:
		return 0
	case errors.As(err, &exit):
		return exit.code
	case errors.Is(err, flag.ErrHelp):
		return 0
	case errors.Is(err, errUsage):
		return 2
	case errors.Is(err, context.Canceled):
		return 130
	}
	fmt.Fprintln(os.Stderr, "capsule:", err)
	if start := new(sandbox.StartError); errors.As(err, &start) {
		return start.Code
	}
	return 1
}

func newApp() (*app, error) {
	if os.Geteuid() != 0 {
		return nil, errors.New("this needs root, so run it again with sudo")
	}
	root := os.Getenv("CAPSULE_ROOT")
	if root == "" {
		root = defaultRoot
	}
	// Overlay mount options cannot contain these characters.
	if !filepath.IsAbs(root) || strings.ContainsAny(root, ":,\\") {
		return nil, fmt.Errorf("CAPSULE_ROOT must be an absolute path without \":\", \",\" or \"\\\": %s", root)
	}
	eng, err := engine.New(root)
	if err != nil {
		return nil, err
	}
	return &app{engine: eng}, nil
}

func printHelp(w io.Writer) {
	_, _ = fmt.Fprint(w, "Capsule runs isolated Linux containers.\n\nUsage: capsule COMMAND [OPTIONS]\n\nCommands:\n")
	all := commands()
	tw := tabwriter.NewWriter(w, 0, 0, 3, ' ', 0)
	for _, name := range sortedKeys(all) {
		if all[name].summary == "" {
			continue
		}
		_, _ = fmt.Fprintf(tw, "  %s\t%s\n", name, all[name].summary)
	}
	_ = tw.Flush()
	_, _ = fmt.Fprint(w, "\nRun \"capsule COMMAND --help\" for a command's options.\n")
}

// flagSet returns a flag set whose help shows how the command is used.
func flagSet(name string) *flag.FlagSet {
	fs := flag.NewFlagSet(name, flag.ContinueOnError)
	fs.Usage = func() {
		cmd := commands()[name]
		_, _ = fmt.Fprintf(fs.Output(), "%s.\n\nUsage: capsule %s %s\n", cmd.summary, name, cmd.usage)
		hasFlags := false
		fs.VisitAll(func(*flag.Flag) { hasFlags = true })
		if hasFlags {
			_, _ = fmt.Fprint(fs.Output(), "\nOptions:\n")
			fs.PrintDefaults()
		}
	}
	return fs
}

// parse reads flags, which can be anywhere on the line, and checks how many
// other arguments there are. A negative maximum means no limit.
func parse(fs *flag.FlagSet, args []string, minimum, maximum int) error {
	var others []string
	for {
		if err := parseLeading(fs, args, 0, -1); err != nil {
			return err
		}
		if fs.NArg() == 0 {
			break
		}
		// Parsing stops at the first argument, so step over it and go on.
		others, args = append(others, fs.Arg(0)), fs.Args()[1:]
	}
	return parseLeading(fs, append([]string{"--"}, others...), minimum, maximum)
}

// parseLeading is like parse, but stops at the first argument that is not a
// flag. Whatever follows belongs to the program that will run in a container.
func parseLeading(fs *flag.FlagSet, args []string, minimum, maximum int) error {
	if err := fs.Parse(splitFlags(fs, args)); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return err
		}
		return errUsage
	}
	if fs.NArg() < minimum || (maximum >= 0 && fs.NArg() > maximum) {
		return fmt.Errorf("wrong number of arguments. Usage: capsule %s %s", fs.Name(), commands()[fs.Name()].usage)
	}
	return nil
}

// splitFlags turns combined flags such as "-it" into "-i -t", which Go's flag
// package does not do. Only flags that take no value can be combined.
func splitFlags(fs *flag.FlagSet, args []string) []string {
	isSwitch := func(name string) bool {
		f := fs.Lookup(name)
		if f == nil {
			return false
		}
		b, ok := f.Value.(interface{ IsBoolFlag() bool })
		return ok && b.IsBoolFlag()
	}
	var split []string
	for i := 0; i < len(args); i++ {
		name := strings.TrimLeft(args[i], "-")
		if name == "" || name == args[i] {
			// Flags end at the first argument, or at "--".
			return append(split, args[i:]...)
		}
		letters := strings.Split(name, "")
		if fs.Lookup(name) == nil && !strings.HasPrefix(args[i], "--") && !slices.ContainsFunc(letters, func(l string) bool { return !isSwitch(l) }) {
			for _, letter := range letters {
				split = append(split, "-"+letter)
			}
			continue
		}
		split = append(split, args[i])
		if fs.Lookup(name) != nil && !isSwitch(name) && i+1 < len(args) {
			i++ // The next argument is this flag's value.
			split = append(split, args[i])
		}
	}
	return split
}

func sortedKeys[V any](m map[string]V) []string { return slices.Sorted(maps.Keys(m)) }

// each runs fn for every argument, so one failure does not stop the rest.
func each(args []string, fn func(string) error) error {
	var errs []error
	for _, arg := range args {
		if err := fn(arg); err != nil {
			errs = append(errs, err)
			continue
		}
		fmt.Println(arg)
	}
	return errors.Join(errs...)
}

func formatSize(n int64) string {
	const unit = 1000
	if n < unit {
		return fmt.Sprintf("%d B", n)
	}
	value, suffix := float64(n), ""
	for _, suffix = range strings.Split("kMGT", "") {
		if value /= unit; value < unit {
			break
		}
	}
	return fmt.Sprintf("%.1f %sB", value, suffix)
}
