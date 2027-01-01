package build

import (
	"slices"
	"strings"
	"testing"
)

func TestParse(t *testing.T) {
	file, err := parse(strings.NewReader(`# syntax comment
ARG VERSION=1
FROM golang:${VERSION} AS Build
RUN apk add \
    # a comment in the middle
    git \

    make
copy --chown=1:2 . /src

FROM alpine
COPY --from=build /bin/app /app
CMD ["/app", "-v"]
ENTRYPOINT [not json
`))
	if err != nil {
		t.Fatal(err)
	}
	if len(file.args) != 1 || len(file.stages) != 2 {
		t.Fatalf("got %d arguments and %d stages", len(file.args), len(file.stages))
	}
	first, second := file.stages[0], file.stages[1]
	if first.name != "build" || first.from.rest != "golang:${VERSION}" {
		t.Errorf("first stage = %+v", first)
	}
	if run := first.steps[0]; run.line != 4 || strings.Join(strings.Fields(run.rest), " ") != "apk add git make" {
		t.Errorf("RUN = %+v", run)
	}
	if cp := first.steps[1]; cp.name != "COPY" || cp.flags["chown"] != "1:2" || cp.rest != ". /src" {
		t.Errorf("COPY = %+v", cp)
	}
	if cmd := second.steps[1]; !slices.Equal(cmd.command, []string{"/app", "-v"}) {
		t.Errorf("CMD = %+v", cmd)
	}
	if entry := second.steps[2]; entry.command != nil || entry.rest != "[not json" {
		t.Errorf("ENTRYPOINT = %+v", entry)
	}
}

func TestParseErrors(t *testing.T) {
	for in, want := range map[string]string{
		"":                                  "no FROM",
		"RUN ls":                            "line 1: RUN: only ARG",
		"FROM a b":                          "line 1: FROM",
		"FROM a\nFLY away":                  "line 2: FLY is not supported",
		"FROM a\nRUN --mount=type=cache ls": "--mount is not supported",
		"FROM a\n\nCOPY":                    "line 3: COPY",
		"FROM a\nRUN <<EOF\nFROM b\nEOF":    "here-documents",
	} {
		if _, err := parse(strings.NewReader(in)); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%q: error %v, want %q", in, err, want)
		}
	}
}

func TestWords(t *testing.T) {
	vars := map[string]string{"A": "one", "B": "two words", "EMPTY": ""}
	lookup := func(name string) (string, bool) { v, ok := vars[name]; return v, ok }
	for in, want := range map[string][]string{
		`a  b`:                     {"a", "b"},
		`$A-${A}x $B`:              {"one-onex", "two words"},
		`"$A b" '$A b'`:            {"one b", "$A b"},
		`\$A a\ b`:                 {"$A", "a b"},
		`${NO:-x} ${A:-x} ${A:+y}`: {"x", "one", "y"},
		`k="" ${EMPTY}`:            {"k=", ""},
		`cost$ 5`:                  {"cost$", "5"},
		`"a\"b\n"`:                 {`a"b\n`},
	} {
		if got, err := words(in, lookup); err != nil || !slices.Equal(got, want) {
			t.Errorf("words(%q) = %q, %v; want %q", in, got, err, want)
		}
	}
	for _, in := range []string{`"open`, `${A`, `${a b}`} {
		if got, err := words(in, lookup); err == nil {
			t.Errorf("words(%q) = %q, want an error", in, got)
		}
	}
}
