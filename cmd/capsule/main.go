// Command capsule runs isolated Linux containers.
package main

import (
	"os"

	"github.com/Luppole/Capsule/internal/cli"
	"github.com/Luppole/Capsule/internal/sandbox"
)

func main() {
	sandbox.Dispatch()
	os.Exit(cli.Main(os.Args[1:]))
}
