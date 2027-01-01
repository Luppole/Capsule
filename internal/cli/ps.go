package cli

import (
	"context"
	"fmt"
	"os"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/Luppole/Capsule/internal/container"
)

const maxCommandWidth = 30

func psCommand(_ context.Context, a *app, args []string) error {
	fs := flagSet("ps")
	all := fs.Bool("a", false, "include containers that are not running")
	quiet := fs.Bool("q", false, "print only IDs")
	if err := parse(fs, args, 0, 0); err != nil {
		return err
	}
	containers, err := a.engine.Containers.List()
	if err != nil {
		return err
	}
	w := tabwriter.NewWriter(os.Stdout, 0, 0, 3, ' ', 0)
	if !*quiet {
		_, _ = fmt.Fprintln(w, "ID\tIMAGE\tCOMMAND\tSTATUS\tPORTS\tNAME")
	}
	for _, c := range containers {
		if !*all && c.State.Status != container.Running {
			continue
		}
		if *quiet {
			_, _ = fmt.Fprintln(w, c.ShortID())
			continue
		}
		var ports []string
		for _, p := range c.Ports {
			ports = append(ports, p.String())
		}
		_, _ = fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%s\t%s\n", c.ShortID(), c.Image, formatCommand(c.Process.Args),
			formatStatus(c.State), strings.Join(ports, ", "), c.Name)
	}
	return w.Flush()
}

func formatCommand(args []string) string {
	// Quoting keeps line breaks and tabs from upsetting the table.
	text := []rune(strings.Join(args, " "))
	if len(text) > maxCommandWidth {
		text = append(text[:maxCommandWidth-1], '…')
	}
	return fmt.Sprintf("%q", string(text))
}

func formatStatus(s container.State) string {
	switch s.Status {
	case container.Running:
		return "Up " + formatDuration(time.Since(s.StartedAt))
	case container.Exited:
		text := fmt.Sprintf("Exited (%d)", s.ExitCode)
		if s.OOMKilled {
			text += " out of memory"
		}
		if !s.FinishedAt.IsZero() {
			text += " " + formatAge(s.FinishedAt)
		}
		return text
	default:
		return "Created"
	}
}
