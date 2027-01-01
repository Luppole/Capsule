package cli

import "github.com/Luppole/Capsule/internal/engine"

// commands is a function because the commands' help text refers back to it.
func commands() map[string]command {
	return map[string]command{
		"pull":   {"IMAGE", "Download an image from a registry", pullCommand},
		"images": {"", "List local images", imagesCommand},
		"rmi":    {"IMAGE...", "Remove images", rmiCommand},
		"run":    {"[OPTIONS] IMAGE [COMMAND...]", "Create and start a container", runCommand},

		"ps":    {"[OPTIONS]", "List containers", psCommand},
		"start": {"CONTAINER...", "Start stopped containers in the background", startCommand},
		"stop":  {"[OPTIONS] CONTAINER...", "Stop running containers", stopCommand},
		"kill":  {"[OPTIONS] CONTAINER...", "Send a signal to running containers", killCommand},
		"rm":    {"[OPTIONS] CONTAINER...", "Delete containers", rmCommand},
		"exec":  {"[OPTIONS] CONTAINER COMMAND...", "Run another program in a running container", execCommand},

		engine.ManagerCommand: {run: manageCommand},
	}
}
