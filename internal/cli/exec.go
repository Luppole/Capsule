package cli

import (
	"context"

	"github.com/Luppole/Capsule/internal/engine"
)

func execCommand(_ context.Context, a *app, args []string) error {
	fs := flagSet("exec")
	var (
		opts  engine.ExecOptions
		stdin bool
		env   list
	)
	interactiveFlags(fs, &stdin, &opts.TTY)
	fs.Var(&env, "e", "set a `NAME=value`, or copy NAME from your environment")
	fs.StringVar(&opts.Cwd, "w", "", "working `directory`")
	fs.StringVar(&opts.User, "u", "", "run as this `user[:group]`")
	if err := parseLeading(fs, args, 2, -1); err != nil {
		return err
	}
	opts.Args, opts.Env = fs.Args()[1:], expandEnv(env)
	streams, err := terminalStreams(stdin, opts.TTY)
	if err != nil {
		return err
	}
	code, err := a.engine.Exec(fs.Arg(0), opts, streams)
	return exitWith(code, err)
}
