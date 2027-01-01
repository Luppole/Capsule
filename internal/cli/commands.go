package cli

import "github.com/Luppole/Capsule/internal/engine"

// commands is a function because the commands' help text refers back to it.
func commands() map[string]command {
	return map[string]command{
		"pull":   {"IMAGE", "Download an image from a registry", pullCommand},
		"images": {"", "List local images", imagesCommand},
		"rmi":    {"IMAGE...", "Remove images", rmiCommand},
		"run":    {"[OPTIONS] IMAGE [COMMAND...]", "Create and start a container", runCommand},

		engine.ManagerCommand: {run: manageCommand},
	}
}
