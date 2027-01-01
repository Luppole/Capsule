package cli

import (
	"testing"
	"time"
)

func TestFormatSize(t *testing.T) {
	for n, want := range map[int64]string{0: "0 B", 999: "999 B", 1000: "1.0 kB", 3_620_000: "3.6 MB", 2_500_000_000: "2.5 GB", 7_000_000_000_000: "7.0 TB"} {
		if got := formatSize(n); got != want {
			t.Errorf("formatSize(%d) = %q, want %q", n, got, want)
		}
	}
}

func TestFormatDuration(t *testing.T) {
	for d, want := range map[time.Duration]string{
		time.Millisecond: "less than a second", time.Second: "1 second", 90 * time.Second: "1 minute",
		3 * time.Hour: "3 hours", 24 * time.Hour: "1 day", 15 * 24 * time.Hour: "2 weeks", 800 * 24 * time.Hour: "2 years",
	} {
		if got := formatDuration(d); got != want {
			t.Errorf("formatDuration(%v) = %q, want %q", d, got, want)
		}
	}
}
