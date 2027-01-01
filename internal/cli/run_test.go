package cli

import (
	"testing"

	"github.com/Luppole/Capsule/internal/sandbox"
)

func TestParseSize(t *testing.T) {
	for in, want := range map[string]int64{"": 0, "100": 100, "64k": 64 << 10, "512m": 512 << 20, "1.5G": 3 << 29, "2gb": 2 << 30} {
		if got, err := parseSize(in); err != nil || got != want {
			t.Errorf("parseSize(%q) = %d, %v; want %d", in, got, err, want)
		}
	}
	for _, in := range []string{"b", "m", "-1", "0", "12x", "nan", "inf", "99999999t"} {
		if got, err := parseSize(in); err == nil {
			t.Errorf("parseSize(%q) = %d, want an error", in, got)
		}
	}
}

func TestParseVolume(t *testing.T) {
	dir := t.TempDir()
	for in, want := range map[string]sandbox.Mount{
		dir + ":/data":    {Source: dir, Target: "/data"},
		dir + ":/data:ro": {Source: dir, Target: "/data", ReadOnly: true},
	} {
		if got, err := parseVolume(in); err != nil || got != want {
			t.Errorf("parseVolume(%q) = %+v, %v", in, got, err)
		}
	}
	for _, in := range []string{dir, ":/data", dir + ":data", dir + ":/data:x", dir + "/missing:/data"} {
		if _, err := parseVolume(in); err == nil {
			t.Errorf("parseVolume(%q) should fail", in)
		}
	}
}
