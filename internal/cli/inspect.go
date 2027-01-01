package cli

import (
	"context"
	"encoding/json"
	"os"
)

func inspectCommand(_ context.Context, a *app, args []string) error {
	fs := flagSet("inspect")
	if err := parse(fs, args, 1, 1); err != nil {
		return err
	}
	c, err := a.engine.Containers.Get(fs.Arg(0))
	if err != nil {
		return err
	}
	encoder := json.NewEncoder(os.Stdout)
	encoder.SetIndent("", "  ")
	encoder.SetEscapeHTML(false)
	return encoder.Encode(c)
}
