package engine

import (
	"errors"
	"io"
	"time"

	"github.com/Luppole/Capsule/internal/container"
	"github.com/Luppole/Capsule/internal/sandbox"
)

// Step is a command that runs while an image is being built.
type Step struct {
	Layers    []string
	Args, Env []string
	Cwd, User string
	Network   string
	Output    io.Writer
}

// RunStep runs a command in a temporary container. If the command succeeds, the
// files that it changed become a new layer.
func (e *Engine) RunStep(s Step, layerID string) (code int, err error) {
	capabilities, err := sandbox.Capabilities(nil, nil)
	if err != nil {
		return 0, err
	}
	c := container.Container{
		Image: "(build)", Layers: s.Layers, Created: time.Now(), Network: s.Network,
		Process: sandbox.Process{Args: s.Args, Env: s.Env, Cwd: s.Cwd, User: s.User, Capabilities: capabilities},
	}
	if err := e.Containers.Add(&c); err != nil {
		return 0, err
	}
	defer func() { err = errors.Join(err, e.Remove(c.ID, true)) }()
	code, err = e.Run(c, Streams{Out: s.Output, Err: s.Output}, nil)
	if err != nil || code != 0 {
		return code, err
	}
	// The overlay was unmounted with the container, so its upper directory now
	// holds exactly what the command changed, in the form of a layer.
	return 0, e.Images.AddLayer(e.Containers.Path(c.ID, "upper"), layerID)
}
