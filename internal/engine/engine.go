// Package engine creates containers and manages them while they run.
//
// Capsule has no daemon. Each running container has one manager process, which
// is the "capsule run" command itself, or a copy in the background when the
// container is detached. Other commands find containers through the store.
package engine

import (
	"errors"
	"slices"
	"time"

	"github.com/Luppole/Capsule/internal/cgroup"
	"github.com/Luppole/Capsule/internal/container"
	"github.com/Luppole/Capsule/internal/image"
	"github.com/Luppole/Capsule/internal/network"
	"github.com/Luppole/Capsule/internal/sandbox"
)

// Engine ties the image and container stores together.
type Engine struct {
	Images     *image.Store
	Containers *container.Store
	network    *network.Network
}

// Options describes a container to create. Empty fields use the image's values.
type Options struct {
	Name         string
	Image        string
	Args         []string
	Entrypoint   *string
	Env          []string
	Cwd          string
	User         string
	Hostname     string
	TTY          bool
	OpenStdin    bool
	ReadOnlyRoot bool
	AutoRemove   bool
	Mounts       []sandbox.Mount
	AddCaps      []string
	DropCaps     []string
	Limits       cgroup.Limits
	Network      string
	Ports        []network.Port
}

// New opens the stores below root.
func New(root string) (*Engine, error) {
	images, err := image.NewStore(root)
	if err != nil {
		return nil, err
	}
	containers, err := container.NewStore(root)
	if err != nil {
		return nil, err
	}
	return &Engine{Images: images, Containers: containers, network: network.New(root)}, nil
}

// Create prepares a container without starting it. The image must be local.
func (e *Engine) Create(opts Options) (container.Container, error) {
	release, err := e.Images.Hold()
	if err != nil {
		return container.Container{}, err
	}
	defer release()
	img, err := e.Images.Get(opts.Image)
	if err != nil {
		return container.Container{}, err
	}
	args, err := commandLine(opts, img.Config)
	if err != nil {
		return container.Container{}, err
	}
	capabilities, err := sandbox.Capabilities(opts.AddCaps, opts.DropCaps)
	if err != nil {
		return container.Container{}, err
	}
	c := container.Container{
		Name:    opts.Name,
		Image:   opts.Image,
		Layers:  img.Layers,
		Created: time.Now(),
		Process: sandbox.Process{
			Args:         args,
			Env:          slices.Concat(img.Config.Env, opts.Env),
			Cwd:          first(opts.Cwd, img.Config.WorkingDir),
			User:         first(opts.User, img.Config.User),
			TTY:          opts.TTY,
			Capabilities: capabilities,
		},
		Hostname:     opts.Hostname,
		OpenStdin:    opts.OpenStdin,
		ReadOnlyRoot: opts.ReadOnlyRoot,
		AutoRemove:   opts.AutoRemove,
		Mounts:       opts.Mounts,
		Limits:       opts.Limits,
		Network:      opts.Network,
		Ports:        opts.Ports,
		StopSignal:   img.Config.StopSignal,
	}
	return c, e.Containers.Add(&c)
}

// commandLine combines the entry point and its arguments. Changing the entry
// point discards the image's arguments, which were meant for the old one.
func commandLine(opts Options, img image.Config) ([]string, error) {
	entrypoint, args := img.Entrypoint, opts.Args
	if opts.Entrypoint != nil {
		entrypoint = nil
		if *opts.Entrypoint != "" {
			entrypoint = []string{*opts.Entrypoint}
		}
	} else if len(args) == 0 {
		args = img.Cmd
	}
	command := slices.Concat(entrypoint, args)
	if len(command) == 0 {
		return nil, errors.New("the image does not say what to run, so add a command")
	}
	return command, nil
}

func first(values ...string) string {
	for _, v := range values {
		if v != "" {
			return v
		}
	}
	return ""
}
