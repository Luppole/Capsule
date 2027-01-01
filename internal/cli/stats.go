package cli

import (
	"context"
	"fmt"
	"io"
	"os"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/Luppole/Capsule/internal/cgroup"
	"github.com/Luppole/Capsule/internal/container"
	"github.com/Luppole/Capsule/internal/terminal"
)

const sampleInterval = time.Second

// sample is one container's usage at one moment.
type sample struct {
	name  string
	at    time.Time
	stats cgroup.Stats
}

func statsCommand(ctx context.Context, a *app, args []string) error {
	fs := flagSet("stats")
	once := fs.Bool("no-stream", false, "print the numbers once and exit")
	if err := parse(fs, args, 0, 0); err != nil {
		return err
	}
	live := !*once && terminal.Is(os.Stdout)
	before, err := a.samples()
	if err != nil {
		return err
	}
	for {
		// Processor use is a rate, so it takes two measurements.
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(sampleInterval):
		}
		after, err := a.samples()
		if err != nil {
			return err
		}
		var table strings.Builder
		writeStats(&table, before, after)
		if live {
			// Move to the top, draw over the old table, and clear what is left.
			fmt.Print("\x1b[H", strings.ReplaceAll(table.String(), "\n", "\x1b[K\n"), "\x1b[J")
		} else {
			fmt.Print(table.String())
		}
		if !live {
			return nil
		}
		before = after
	}
}

func (a *app) samples() (map[string]sample, error) {
	containers, err := a.engine.Containers.List()
	if err != nil {
		return nil, err
	}
	samples := map[string]sample{}
	for _, c := range containers {
		if c.State.Status != container.Running {
			continue
		}
		stats, err := cgroup.Open(c.ID).Stats()
		if err != nil {
			continue // It has just exited.
		}
		samples[c.ID] = sample{name: c.Name, at: time.Now(), stats: stats}
	}
	return samples, nil
}

func writeStats(out io.Writer, before, after map[string]sample) {
	w := tabwriter.NewWriter(out, 0, 0, 3, ' ', 0)
	_, _ = fmt.Fprintln(w, "ID\tNAME\tCPU\tMEMORY\tLIMIT\tPROCESSES")
	for _, id := range sortedKeys(after) {
		now := after[id]
		cpu := 0.0
		if old, ok := before[id]; ok {
			cpu = 100 * float64(now.stats.CPU-old.stats.CPU) / float64(now.at.Sub(old.at))
		}
		limit := "none"
		if now.stats.MemoryLimit > 0 {
			limit = formatSize(now.stats.MemoryLimit)
		}
		_, _ = fmt.Fprintf(w, "%s\t%s\t%.1f%%\t%s\t%s\t%d\n", id[:12], now.name, cpu, formatSize(now.stats.Memory), limit, now.stats.Pids)
	}
	_ = w.Flush()
}
