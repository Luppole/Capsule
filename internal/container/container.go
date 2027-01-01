// Package container records the configuration and state of every container.
package container

import (
	"fmt"
	"time"

	"github.com/Luppole/Capsule/internal/cgroup"
	"github.com/Luppole/Capsule/internal/network"
	"github.com/Luppole/Capsule/internal/sandbox"
)

// Network modes.
const (
	NetworkBridge = "bridge"
	NetworkNone   = "none"
	NetworkHost   = "host"
)

// Status is a stage in a container's life.
type Status string

// The stages, in the order that a container passes through them.
const (
	Created Status = "created"
	Running Status = "running"
	Exited  Status = "exited"
)

// Container is the part that stays the same after creation.
type Container struct {
	ID           string          `json:"id"`
	Name         string          `json:"name"`
	Image        string          `json:"image"`
	Layers       []string        `json:"layers"`
	Created      time.Time       `json:"created"`
	Process      sandbox.Process `json:"process"`
	Hostname     string          `json:"hostname"`
	OpenStdin    bool            `json:"openStdin"`
	ReadOnlyRoot bool            `json:"readOnlyRoot"`
	AutoRemove   bool            `json:"autoRemove"`
	Mounts       []sandbox.Mount `json:"mounts,omitempty"`
	Limits       cgroup.Limits   `json:"limits"`
	Network      string          `json:"network"`
	Ports        []network.Port  `json:"ports,omitempty"`
	StopSignal   string          `json:"stopSignal,omitempty"`
}

// ShortID returns the form of the ID that is shown to users.
func (c Container) ShortID() string { return c.ID[:min(12, len(c.ID))] }

// State is the part that changes while a container runs.
type State struct {
	Status     Status    `json:"status"`
	PID        int       `json:"pid,omitempty"`
	IP         string    `json:"ip,omitempty"`
	StartedAt  time.Time `json:"startedAt,omitzero"`
	FinishedAt time.Time `json:"finishedAt,omitzero"`
	ExitCode   int       `json:"exitCode"`
	OOMKilled  bool      `json:"oomKilled,omitempty"`
	Error      string    `json:"error,omitempty"`
}

// Info combines both parts.
type Info struct {
	Container
	State State `json:"state"`
}

// NotRunningError reports a command that needs a running container.
type NotRunningError struct{ Name string }

func (e NotRunningError) Error() string { return fmt.Sprintf("container %s is not running", e.Name) }
