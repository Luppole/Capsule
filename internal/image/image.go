// Package image stores images and the layers that they are made of.
package image

import "time"

// Config holds the defaults that an image sets for its containers. The field
// names match the OCI image specification.
type Config struct {
	User         string              `json:"User,omitempty"`
	Env          []string            `json:"Env,omitempty"`
	Entrypoint   []string            `json:"Entrypoint,omitempty"`
	Cmd          []string            `json:"Cmd,omitempty"`
	WorkingDir   string              `json:"WorkingDir,omitempty"`
	ExposedPorts map[string]struct{} `json:"ExposedPorts,omitempty"`
	Labels       map[string]string   `json:"Labels,omitempty"`
	StopSignal   string              `json:"StopSignal,omitempty"`
}

// Image is an entry in the local store.
type Image struct {
	ID      string    `json:"id"`
	Created time.Time `json:"created"`
	Size    int64     `json:"size"`
	// Layers names directories in the store, from the bottom layer to the top.
	Layers []string `json:"layers"`
	Config Config   `json:"config"`
}

// ShortID returns the form of the ID that is shown to users.
func (i Image) ShortID() string { return i.ID[:min(12, len(i.ID))] }

// document is the part of an OCI image configuration that capsule uses.
type document struct {
	Created *time.Time `json:"created"`
	Config  Config     `json:"config"`
	RootFS  struct {
		DiffIDs []string `json:"diff_ids"`
	} `json:"rootfs"`
}
