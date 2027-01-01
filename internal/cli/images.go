package cli

import (
	"context"
	"fmt"
	"os"
	"text/tabwriter"
	"time"

	"github.com/Luppole/Capsule/internal/image"
	"github.com/Luppole/Capsule/internal/reference"
)

func pullCommand(ctx context.Context, a *app, args []string) error {
	fs := flagSet("pull")
	if err := parse(fs, args, 1, 1); err != nil {
		return err
	}
	_, err := a.pull(ctx, fs.Arg(0))
	return err
}

func (a *app) pull(ctx context.Context, name string) (image.Image, error) {
	ref, err := reference.Parse(name)
	if err != nil {
		return image.Image{}, err
	}
	fmt.Fprintln(os.Stderr, "Pulling", ref.Familiar())
	img, err := a.images.Pull(ctx, ref, newProgress(os.Stderr))
	if err != nil {
		return image.Image{}, err
	}
	fmt.Fprintf(os.Stderr, "Pulled %s (%s, %s)\n", ref.Familiar(), img.ShortID(), formatSize(img.Size))
	return img, nil
}

func imagesCommand(_ context.Context, a *app, args []string) error {
	fs := flagSet("images")
	if err := parse(fs, args, 0, 0); err != nil {
		return err
	}
	images, err := a.images.List()
	if err != nil {
		return err
	}
	w := tabwriter.NewWriter(os.Stdout, 0, 0, 3, ' ', 0)
	_, _ = fmt.Fprintln(w, "IMAGE\tID\tCREATED\tLAYERS\tSIZE")
	for _, img := range images {
		_, _ = fmt.Fprintf(w, "%s\t%s\t%s\t%d\t%s\n", img.Name, img.ShortID(), formatAge(img.Created), len(img.Layers), formatSize(img.Size))
	}
	return w.Flush()
}

func rmiCommand(_ context.Context, a *app, args []string) error {
	fs := flagSet("rmi")
	if err := parse(fs, args, 1, -1); err != nil {
		return err
	}
	if err := each(fs.Args(), a.images.Remove); err != nil {
		return err
	}
	return a.images.Prune(func() ([]string, error) { return nil, nil })
}

func formatAge(t time.Time) string {
	if t.IsZero() || t.Unix() <= 0 {
		return "unknown"
	}
	return formatDuration(time.Since(t)) + " ago"
}

func formatDuration(d time.Duration) string {
	const day = 24 * time.Hour
	units := []struct {
		size time.Duration
		name string
	}{{365 * day, "year"}, {30 * day, "month"}, {7 * day, "week"}, {day, "day"}, {time.Hour, "hour"}, {time.Minute, "minute"}, {time.Second, "second"}}
	for _, unit := range units {
		if n := int(d / unit.size); n == 1 {
			return "1 " + unit.name
		} else if n > 1 {
			return fmt.Sprintf("%d %ss", n, unit.name)
		}
	}
	return "less than a second"
}
