package cli

import (
	"context"
	"os"

	"github.com/Luppole/Capsule/internal/engine"
)

func logsCommand(ctx context.Context, a *app, args []string) error {
	fs := flagSet("logs")
	opts := engine.LogOptions{}
	fs.BoolVar(&opts.Follow, "f", false, "keep printing new output")
	fs.BoolVar(&opts.Timestamps, "t", false, "print the time of each line")
	fs.IntVar(&opts.Tail, "tail", -1, "print only the last `number` of lines")
	if err := parse(fs, args, 1, 1); err != nil {
		return err
	}
	return a.engine.Logs(ctx, fs.Arg(0), opts, os.Stdout, os.Stderr)
}
