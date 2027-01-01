package reference

import (
	"strings"
	"testing"
)

func TestParse(t *testing.T) {
	digest := "sha256:" + strings.Repeat("a", 64)
	tests := []struct{ in, full, familiar string }{
		{"alpine", "docker.io/library/alpine:latest", "alpine:latest"},
		{"alpine:3.20", "docker.io/library/alpine:3.20", "alpine:3.20"},
		{"user/app", "docker.io/user/app:latest", "user/app:latest"},
		{"index.docker.io/library/redis:7", "docker.io/library/redis:7", "redis:7"},
		{"ghcr.io/owner/app:v1", "ghcr.io/owner/app:v1", "ghcr.io/owner/app:v1"},
		{"localhost:5000/app", "localhost:5000/app:latest", "localhost:5000/app:latest"},
		{"localhost/app:dev", "localhost/app:dev", "localhost/app:dev"},
		{"alpine@" + digest, "docker.io/library/alpine@" + digest, "alpine@" + digest},
	}
	for _, tt := range tests {
		t.Run(tt.in, func(t *testing.T) {
			ref, err := Parse(tt.in)
			if err != nil {
				t.Fatal(err)
			}
			if ref.String() != tt.full {
				t.Errorf("String() = %q, want %q", ref, tt.full)
			}
			if ref.Familiar() != tt.familiar {
				t.Errorf("Familiar() = %q, want %q", ref.Familiar(), tt.familiar)
			}
		})
	}
}

func TestParseRejectsInvalidNames(t *testing.T) {
	for _, in := range []string{"", "Alpine", "alpine:", "a//b", "../etc", "alpine@sha256:123", "alpine:bad tag", "-x"} {
		if ref, err := Parse(in); err == nil {
			t.Errorf("Parse(%q) = %v, want an error", in, ref)
		}
	}
}
