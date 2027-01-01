package cli

import (
	"context"
	"time"

	"github.com/Luppole/Capsule/internal/engine"
)

func startCommand(_ context.Context, a *app, args []string) error {
	fs := flagSet("start")
	if err := parse(fs, args, 1, -1); err != nil {
		return err
	}
	return each(fs.Args(), func(name string) error {
		c, err := a.engine.Containers.Get(name)
		if err != nil {
			return err
		}
		return a.engine.StartDetached(c.Container)
	})
}

func stopCommand(_ context.Context, a *app, args []string) error {
	fs := flagSet("stop")
	timeout := fs.Int("t", 10, "`seconds` to wait before killing the container")
	if err := parse(fs, args, 1, -1); err != nil {
		return err
	}
	return each(fs.Args(), func(name string) error {
		return a.engine.Stop(name, time.Duration(*timeout)*time.Second)
	})
}

func killCommand(_ context.Context, a *app, args []string) error {
	fs := flagSet("kill")
	name := fs.String("s", "KILL", "`signal` to send")
	if err := parse(fs, args, 1, -1); err != nil {
		return err
	}
	sig, err := engine.ParseSignal(*name)
	if err != nil {
		return err
	}
	return each(fs.Args(), func(name string) error { return a.engine.Signal(name, sig) })
}

func rmCommand(_ context.Context, a *app, args []string) error {
	fs := flagSet("rm")
	force := fs.Bool("f", false, "kill the container first if it is running")
	if err := parse(fs, args, 1, -1); err != nil {
		return err
	}
	return each(fs.Args(), func(name string) error { return a.engine.Remove(name, *force) })
}
