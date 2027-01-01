package cli

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/Luppole/Capsule/internal/build"
	"github.com/Luppole/Capsule/internal/container"
	"github.com/Luppole/Capsule/internal/reference"
)

func buildCommand(ctx context.Context, a *app, args []string) error {
	fs := flagSet("build")
	var names, buildArgs list
	opts := build.Options{Args: map[string]string{}, Output: os.Stdout, Pull: a.pull}
	fs.Var(&names, "t", "`name` for the image")
	fs.Var(&buildArgs, "build-arg", "set an ARG, as `NAME=value`")
	fs.StringVar(&opts.Dockerfile, "f", "", "`path` of the Dockerfile (default: Dockerfile in the build directory)")
	fs.StringVar(&opts.Network, "network", container.NetworkBridge, "network `mode` for RUN: bridge, none or host")
	fs.BoolVar(&opts.NoCache, "no-cache", false, "run every step again")
	if err := parse(fs, args, 1, 1); err != nil {
		return err
	}
	var err error
	if opts.Context, err = filepath.Abs(fs.Arg(0)); err != nil {
		return err
	}
	if opts.Dockerfile == "" {
		opts.Dockerfile = filepath.Join(opts.Context, "Dockerfile")
	}
	if err := checkNetwork(opts.Network); err != nil {
		return err
	}
	for _, name := range names {
		ref, err := reference.Parse(name)
		if err != nil {
			return err
		}
		opts.Names = append(opts.Names, ref)
	}
	for _, arg := range expandEnv(buildArgs) {
		name, value, _ := strings.Cut(arg, "=")
		opts.Args[name] = value
	}
	img, err := build.Run(ctx, a.engine, opts)
	if err != nil {
		return err
	}
	fmt.Printf("Built %s (%s)\n", img.ShortID(), formatSize(img.Size))
	return nil
}
