// Command capsule runs isolated Linux containers.
package main

import (
	"os"

	"github.com/Luppole/Capsule/internal/cli"
)

func main() {
	os.Exit(cli.Main(os.Args[1:]))
}
