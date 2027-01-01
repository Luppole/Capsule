// Package cli implements the capsule command line.
package cli

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"slices"
	"strings"
	"text/tabwriter"

	"golang.org/x/sys/unix"

	"github.com/Luppole/Capsule/internal/image"
)

const defaultRoot = "/var/lib/capsule"

// Version is set at build time.
var Version = "dev"

// command is one subcommand, such as "pull".
type command struct {
	usage   string
	summary string
	run     func(ctx context.Context, a *app, args []string) error
}

// app holds what every command needs.
type app struct {
	root   string
	images *image.Store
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
	images, err := image.NewStore(root)
	if err != nil {
		return nil, err
	}
	return &app{root: root, images: images}, nil
}

func printHelp(w io.Writer) {
	_, _ = fmt.Fprint(w, "Capsule runs isolated Linux containers.\n\nUsage: capsule COMMAND [OPTIONS]\n\nCommands:\n")
	all := commands()
	names := make([]string, 0, len(all))
	for name := range all {
		names = append(names, name)
	}
	slices.Sort(names)
	tw := tabwriter.NewWriter(w, 0, 0, 3, ' ', 0)
	for _, name := range names {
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

// parse reads flags and checks how many arguments follow. A negative maximum
// means no limit.
func parse(fs *flag.FlagSet, args []string, minimum, maximum int) error {
	if err := fs.Parse(args); err != nil {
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
