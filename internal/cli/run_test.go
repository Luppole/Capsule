package cli

import (
	"strings"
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

func TestParseAllowsFlagsAnywhere(t *testing.T) {
	fs := flagSet("logs")
	follow := fs.Bool("f", false, "")
	if err := parse(fs, []string{"web", "-f"}, 1, 1); err != nil || !*follow || fs.Arg(0) != "web" {
		t.Errorf("err = %v, follow = %v, args = %v", err, *follow, fs.Args())
	}
	if err := parse(flagSet("logs"), []string{"a", "b"}, 1, 1); err == nil {
		t.Error("too many arguments should fail")
	}

	fs = flagSet("run")
	if err := parseLeading(fs, []string{"alpine", "ls", "-l"}, 1, -1); err != nil || fs.NArg() != 3 {
		t.Errorf("err = %v, args = %v", err, fs.Args())
	}
}

func TestSplitFlags(t *testing.T) {
	fs := flagSet("run")
	for _, name := range []string{"i", "t", "d", "rm"} {
		fs.Bool(name, false, "")
	}
	fs.String("e", "", "")
	for in, want := range map[string]string{
		"-it alpine -it":   "-i -t alpine -it",
		"-dit --rm alpine": "-d -i -t --rm alpine",
		"-rm alpine":       "-rm alpine",
		"-e -it alpine":    "-e -it alpine",
		"-e=-it -i alpine": "-e=-it -i alpine",
		"-ix alpine":       "-ix alpine",
		"--it alpine":      "--it alpine",
		"-- -it":           "-- -it",
	} {
		if got := strings.Join(splitFlags(fs, strings.Fields(in)), " "); got != want {
			t.Errorf("splitFlags(%q) = %q, want %q", in, got, want)
		}
	}
}
