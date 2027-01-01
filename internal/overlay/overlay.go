// Package overlay stacks image layers into one writable filesystem.
package overlay

import (
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"

	"golang.org/x/sys/unix"
)

// FS describes an overlay mount.
type FS struct {
	// LayersDir holds the directories named by Layers.
	LayersDir string
	// Layers lists the read-only layers from bottom to top.
	Layers []string
	// Upper receives every change, and Work is scratch space for the kernel.
	Upper, Work string
	// Target is where the combined filesystem appears.
	Target string
}

// Mount creates the filesystem's directories and mounts it.
func (o FS) Mount() (err error) {
	for _, dir := range []string{o.Upper, o.Work, o.Target} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return err
		}
	}
	layers := slices.Clone(o.Layers)
	// The kernel expects the top layer first.
	slices.Reverse(layers)
	if len(layers) == 0 {
		// An image built from scratch has no layers, but overlayfs needs one.
		empty := o.Upper + "-empty"
		if err := os.MkdirAll(empty, 0o755); err != nil {
			return err
		}
		layers = []string{empty}
	}

	// All options must fit in one page. Relative names are much shorter, which
	// leaves room for about 110 layers.
	previous, err := os.Getwd()
	if err != nil {
		return err
	}
	if err := os.Chdir(o.LayersDir); err != nil {
		return err
	}
	defer func() { err = errors.Join(err, os.Chdir(previous)) }()

	options := fmt.Sprintf("lowerdir=%s,upperdir=%s,workdir=%s", strings.Join(layers, ":"), o.Upper, o.Work)
	if len(options) >= os.Getpagesize() {
		return fmt.Errorf("the image has too many layers (%d)", len(layers))
	}
	// Images never need device nodes of their own, so nodev closes that door.
	if err := unix.Mount("overlay", o.Target, "overlay", unix.MS_NODEV, options); err != nil {
		return fmt.Errorf("mount overlay filesystem: %w", err)
	}
	return nil
}

// Unmount detaches the filesystem.
func (o FS) Unmount() error { return unix.Unmount(o.Target, unix.MNT_DETACH) }
