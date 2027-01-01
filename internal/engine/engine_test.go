package engine

import (
	"slices"
	"testing"

	"github.com/Luppole/Capsule/internal/image"
)

func TestCommandLine(t *testing.T) {
	img := image.Config{Entrypoint: []string{"/entry"}, Cmd: []string{"default"}}
	shell, none := "sh", ""
	tests := []struct {
		name string
		img  image.Config
		opts Options
		want []string
	}{
		{"image defaults", img, Options{}, []string{"/entry", "default"}},
		{"new arguments", img, Options{Args: []string{"a", "b"}}, []string{"/entry", "a", "b"}},
		{"new entry point", img, Options{Entrypoint: &shell}, []string{"sh"}},
		{"no entry point", img, Options{Entrypoint: &none, Args: []string{"ls"}}, []string{"ls"}},
	}
	for _, tt := range tests {
		if got, err := commandLine(tt.opts, tt.img); err != nil || !slices.Equal(got, tt.want) {
			t.Errorf("%s: %v, %v; want %v", tt.name, got, err, tt.want)
		}
	}
	if got, err := commandLine(Options{}, image.Config{}); err == nil {
		t.Errorf("an image with no command gave %v", got)
	}
}
