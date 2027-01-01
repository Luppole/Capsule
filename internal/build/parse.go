// Package build creates images from a Dockerfile.
package build

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
)

// instruction is one line of a Dockerfile, after joining continued lines.
type instruction struct {
	line    int
	text    string            // the whole line, for messages
	name    string            // upper case, such as "COPY"
	flags   map[string]string // such as "from" in "--from=build"
	rest    string            // everything after the flags
	command []string          // set when rest is a JSON list
}

func (i instruction) errorf(format string, args ...any) error {
	return fmt.Errorf("line %d: %s: %w", i.line, i.name, fmt.Errorf(format, args...))
}

// stage is the part of a Dockerfile that starts with one FROM.
type stage struct {
	name  string
	from  instruction
	steps []instruction
}

type dockerfile struct {
	// args holds the ARG lines that come before the first FROM.
	args   []instruction
	stages []stage
}

var knownInstructions = []string{
	"ADD", "ARG", "CMD", "COPY", "ENTRYPOINT", "ENV", "EXPOSE", "FROM", "LABEL", "MAINTAINER", "RUN",
	"STOPSIGNAL", "USER", "VOLUME", "WORKDIR",
}

// allowedFlags lists the flags that Capsule understands. Ignoring others could
// build something different from what the author meant.
var allowedFlags = map[string][]string{"COPY": {"from", "chown"}, "ADD": {"chown"}}

func parse(r io.Reader) (*dockerfile, error) {
	lines, err := joinLines(r)
	if err != nil {
		return nil, err
	}
	file := &dockerfile{}
	for _, line := range lines {
		ins, err := parseInstruction(line)
		if err != nil {
			return nil, err
		}
		if ins.name == "FROM" {
			s := stage{from: ins}
			fields := strings.Fields(ins.rest)
			if len(fields) == 3 && strings.EqualFold(fields[1], "AS") {
				s.name = strings.ToLower(fields[2])
			} else if len(fields) != 1 {
				return nil, ins.errorf("use FROM image, or FROM image AS name")
			}
			s.from.rest = fields[0]
			file.stages = append(file.stages, s)
			continue
		}
		if len(file.stages) == 0 {
			if ins.name != "ARG" {
				return nil, ins.errorf("only ARG can come before the first FROM")
			}
			file.args = append(file.args, ins)
			continue
		}
		last := &file.stages[len(file.stages)-1]
		last.steps = append(last.steps, ins)
	}
	if len(file.stages) == 0 {
		return nil, errors.New("the Dockerfile has no FROM line")
	}
	return file, nil
}

type numberedLine struct {
	number int
	text   string
}

// joinLines drops comments and joins lines that end in a backslash.
func joinLines(r io.Reader) ([]numberedLine, error) {
	var lines []numberedLine
	var current strings.Builder
	start := 0
	flush := func() {
		if text := strings.TrimSpace(current.String()); text != "" {
			lines = append(lines, numberedLine{start, text})
		}
		current.Reset()
		start = 0
	}
	scanner := bufio.NewScanner(r)
	scanner.Buffer(nil, 1<<20)
	for number := 1; scanner.Scan(); number++ {
		text := strings.TrimSpace(scanner.Text())
		// Comments and empty lines may sit in the middle of a long command.
		if text == "" || strings.HasPrefix(text, "#") {
			continue
		}
		if start == 0 {
			start = number
		}
		body, continued := strings.CutSuffix(text, "\\")
		current.WriteString(body)
		if !continued {
			flush()
		}
	}
	flush()
	return lines, scanner.Err()
}

func parseInstruction(line numberedLine) (instruction, error) {
	name, rest, _ := strings.Cut(strings.ReplaceAll(line.text, "\t", " "), " ")
	ins := instruction{line: line.number, text: strings.Join(strings.Fields(line.text), " "), name: strings.ToUpper(name), flags: map[string]string{}}
	if !slices.Contains(knownInstructions, ins.name) {
		return ins, fmt.Errorf("line %d: %s is not supported", line.number, name)
	}
	rest = strings.TrimSpace(rest)
	for strings.HasPrefix(rest, "--") {
		var flag string
		flag, rest, _ = strings.Cut(rest, " ")
		rest = strings.TrimSpace(rest)
		key, value, _ := strings.Cut(strings.TrimPrefix(flag, "--"), "=")
		if !slices.Contains(allowedFlags[ins.name], key) {
			return ins, ins.errorf("--%s is not supported", key)
		}
		ins.flags[key] = value
	}
	if rest == "" {
		return ins, ins.errorf("something is missing after it")
	}
	if ins.name == "RUN" && strings.Contains(rest, "<<") && strings.HasPrefix(strings.TrimSpace(rest), "<<") {
		return ins, ins.errorf("here-documents are not supported")
	}
	ins.rest = rest
	if strings.HasPrefix(rest, "[") {
		// Anything that is not a valid list is a shell command, like in Docker.
		if err := json.Unmarshal([]byte(rest), &ins.command); err != nil {
			ins.command = nil
		}
	}
	return ins, nil
}

// words splits text at spaces. Quotes group words together, and a backslash
// takes the next character literally. Variables are replaced outside of single
// quotes.
func words(text string, lookup func(string) (string, bool)) ([]string, error) {
	var result []string
	var word strings.Builder
	inWord := false
	quote := byte(0)
	for i := 0; i < len(text); i++ {
		c := text[i]
		switch {
		case quote == '\'' && c != '\'':
			word.WriteByte(c)
		case c == '\\' && i+1 < len(text):
			i++
			if quote == '"' && !strings.ContainsRune(`"\$`, rune(text[i])) {
				word.WriteByte('\\')
			}
			word.WriteByte(text[i])
			inWord = true
		case quote == 0 && (c == '"' || c == '\''):
			quote, inWord = c, true
		case c == quote:
			quote = 0
		case quote == 0 && (c == ' ' || c == '\t'):
			if inWord {
				result = append(result, word.String())
			}
			word.Reset()
			inWord = false
		case c == '$':
			value, length, err := variable(text[i:], lookup)
			if err != nil {
				return nil, err
			}
			word.WriteString(value)
			i += length - 1
			inWord = true
		default:
			word.WriteByte(c)
			inWord = true
		}
	}
	if quote != 0 {
		return nil, fmt.Errorf("a %c quote is never closed", quote)
	}
	if inWord {
		result = append(result, word.String())
	}
	return result, nil
}

// variable reads $NAME, ${NAME}, ${NAME:-default} or ${NAME:+alternative} from
// the start of text, and returns its value and its length in the text.
func variable(text string, lookup func(string) (string, bool)) (value string, length int, err error) {
	if !strings.HasPrefix(text, "${") {
		end := 1
		for end < len(text) && isNameByte(text[end]) {
			end++
		}
		if end == 1 {
			return "$", 1, nil
		}
		value, _ = lookup(text[1:end])
		return value, end, nil
	}
	end := strings.IndexByte(text, '}')
	if end < 0 {
		return "", 0, errors.New("a ${ is never closed")
	}
	name, fallback, hasDefault := strings.Cut(text[2:end], ":-")
	name, alternative, hasAlternative := strings.Cut(name, ":+")
	if name == "" || strings.ContainsFunc(name, func(r rune) bool { return r > 127 || !isNameByte(byte(r)) }) {
		return "", 0, fmt.Errorf("cannot read %s", text[:end+1])
	}
	value, _ = lookup(name)
	switch {
	case hasDefault && value == "":
		value = fallback
	case hasAlternative && value != "":
		value = alternative
	}
	return value, end + 1, nil
}

func isNameByte(c byte) bool {
	return c == '_' || (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9')
}
