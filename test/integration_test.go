// Package test runs the real program against real containers. It needs root, a
// network connection to download Alpine, and CAPSULE_INTEGRATION=1.
//
// Scripts must be harmless on the host too, in case isolation ever breaks.
package test

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

const image = "alpine:3.22"

var binary string

func TestMain(m *testing.M) {
	if os.Getenv("CAPSULE_INTEGRATION") == "" {
		fmt.Println("skipping: set CAPSULE_INTEGRATION=1 and run as root")
		return
	}
	os.Exit(setup(m))
}

func setup(m *testing.M) int {
	dir, err := os.MkdirTemp("", "capsule-test-")
	if err != nil {
		panic(err)
	}
	defer func() { _ = os.RemoveAll(dir) }()
	binary = filepath.Join(dir, "capsule")
	build := exec.Command("go", "build", "-o", binary, "../cmd/capsule")
	build.Env = append(os.Environ(), "CGO_ENABLED=0")
	if out, err := build.CombinedOutput(); err != nil {
		fmt.Printf("build: %v\n%s", err, out)
		return 1
	}
	if err := os.Setenv("CAPSULE_ROOT", filepath.Join(dir, "root")); err != nil {
		panic(err)
	}
	if out, err := exec.Command(binary, "pull", image).CombinedOutput(); err != nil {
		fmt.Printf("pull: %v\n%s", err, out)
		return 1
	}
	return m.Run()
}

type result struct {
	stdout, stderr string
	code           int
}

func capsuleWithInput(t *testing.T, input io.Reader, args ...string) result {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), binary, args...)
	var stdout, stderr bytes.Buffer
	cmd.Stdin, cmd.Stdout, cmd.Stderr = input, &stdout, &stderr
	err := cmd.Run()
	if exit := new(exec.ExitError); err != nil && !errors.As(err, &exit) {
		t.Fatal(err)
	}
	return result{stdout.String(), stderr.String(), cmd.ProcessState.ExitCode()}
}

func capsule(t *testing.T, args ...string) result {
	t.Helper()
	return capsuleWithInput(t, nil, args...)
}

// must runs a command that has to succeed, and returns its trimmed output.
func must(t *testing.T, args ...string) string {
	t.Helper()
	r := capsule(t, args...)
	if r.code != 0 {
		t.Fatalf("capsule %s: exit code %d\n%s%s", strings.Join(args, " "), r.code, r.stdout, r.stderr)
	}
	return strings.TrimSpace(r.stdout)
}

// sh runs a script in a new container. Any options go before the image.
func sh(t *testing.T, script string, options ...string) result {
	t.Helper()
	args := append([]string{"run", "--rm"}, options...)
	return capsule(t, append(args, image, "sh", "-c", script)...)
}

// background starts a container that is deleted when the test ends.
func background(t *testing.T, script string, options ...string) (name string) {
	t.Helper()
	name = strings.ReplaceAll(t.Name(), "/", "-")
	args := append([]string{"run", "-d", "--name", name}, options...)
	must(t, append(args, image, "sh", "-c", script)...)
	t.Cleanup(func() { _ = exec.Command(binary, "rm", "-f", name).Run() })
	return name
}

// eventually retries until check succeeds.
func eventually(t *testing.T, what string, check func() bool) {
	t.Helper()
	for deadline := time.Now().Add(10 * time.Second); !check(); time.Sleep(50 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting until %s", what)
		}
	}
}

func TestExitCodes(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		command []string
		want    int
	}{
		{[]string{"true"}, 0},
		{[]string{"sh", "-c", "exit 7"}, 7},
		{[]string{"missing-program"}, 127},
		{[]string{"/etc/passwd"}, 126},
	} {
		if r := capsule(t, append([]string{"run", "--rm", image}, tt.command...)...); r.code != tt.want {
			t.Errorf("%v: exit code %d, want %d (%s)", tt.command, r.code, tt.want, r.stderr)
		}
	}
}

func TestIsolation(t *testing.T) {
	t.Parallel()
	hostname, err := os.Hostname()
	if err != nil {
		t.Fatal(err)
	}
	tests := []struct{ name, script, want string }{
		{"own process IDs", "echo $$", "1"},
		{"own hostname", "test \"$(hostname)\" != '" + hostname + "' && echo ok", "ok"},
		{"no host files", "test -e " + binary + " || echo gone", "gone"},
		{"own filesystem root", "cat /../etc/alpine-release | cut -d. -f1,2", "3.22"},
		{"no leaked files", "ls /proc/self/fd | wc -l", "4"},
		{"no mounting", "mount -t tmpfs x /mnt 2>/dev/null || echo blocked", "blocked"},
		{"no new namespaces", "unshare -U true 2>/dev/null || echo blocked", "blocked"},
		{"no device nodes", "mknod /tmp/capsule-null c 1 3 2>/dev/null || echo blocked", "blocked"},
		{"no kernel settings", "grep ' /proc/sys ' /proc/mounts | cut -d ' ' -f 4 | cut -d , -f 1", "ro"},
		{"hidden kernel memory", "test -s /proc/kcore || echo hidden", "hidden"},
		{"no new privileges", "grep NoNewPrivs /proc/self/status", "NoNewPrivs:\t1"},
		{"system call filter", "grep Seccomp: /proc/self/status", "Seccomp:\t2"},
		{"fewer capabilities", "grep CapEff /proc/self/status", "CapEff:\t00000000a00425fb"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := sh(t, tt.script)
			if got := strings.TrimSpace(r.stdout); got != tt.want {
				t.Errorf("got %q, want %q (%s)", got, tt.want, r.stderr)
			}
		})
	}
}

func TestOptions(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "file"), []byte("from host"), 0o644); err != nil {
		t.Fatal(err)
	}
	tests := []struct {
		name, script, want string
		options            []string
	}{
		{"environment", "echo $A $HOME", "b /root", []string{"-e", "A=b"}},
		{"user", "id -u; id -g; id -G", "65534\n65534\n65534", []string{"-u", "nobody"}},
		{"user can write to stdout by name", "echo hi >/dev/stdout", "hi", []string{"-u", "nobody"}},
		{"working directory", "pwd", "/new/dir", []string{"-w", "/new/dir"}},
		{"hostname", "hostname; cat /etc/hostname", "box\nbox", []string{"--hostname", "box"}},
		{"volume", "cat /data/file; touch /data/new", "from host", []string{"-v", dir + ":/data"}},
		{"read-only volume", "touch /data/x 2>/dev/null || echo blocked", "blocked", []string{"-v", dir + ":/data:ro"}},
		{"read-only root", "touch /capsule 2>/dev/null || echo blocked; touch /tmp/capsule && echo ok", "blocked\nok", []string{"--read-only", "--tmpfs", "/tmp"}},
		{"dropped capabilities", "grep CapEff /proc/self/status", "CapEff:\t0000000000000000", []string{"--cap-drop", "ALL"}},
		{"added capability", "grep CapEff /proc/self/status", "CapEff:\t0000000000000400", []string{"--cap-drop", "ALL", "--cap-add", "NET_BIND_SERVICE"}},
		{"no network", "ls /sys/class/net", "lo", []string{"--network", "none"}},
		{"terminal", "tty", "/dev/pts/0", []string{"-t"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := sh(t, tt.script, tt.options...)
			got := strings.TrimSpace(strings.ReplaceAll(r.stdout, "\r\n", "\n"))
			if got != tt.want {
				t.Errorf("got %q, want %q (%s)", got, tt.want, r.stderr)
			}
		})
	}
	if _, err := os.Stat(filepath.Join(dir, "new")); err != nil {
		t.Errorf("a file written to a volume is missing on the host: %v", err)
	}
}

func TestInput(t *testing.T) {
	t.Parallel()
	if r := capsuleWithInput(t, strings.NewReader("hello"), "run", "--rm", "-i", image, "cat"); r.stdout != "hello" {
		t.Errorf("with -i: %+v", r)
	}
	if r := capsuleWithInput(t, strings.NewReader("hello"), "run", "--rm", image, "cat"); r.stdout != "" {
		t.Errorf("without -i: %+v", r)
	}
}

func TestMemoryLimit(t *testing.T) {
	t.Parallel()
	// This needs about 100 MB, which the host can spare.
	name := background(t, "head -c 100m /dev/zero | tail -n 1 >/dev/null; exit 5", "--memory", "32m")
	eventually(t, "the container exits", func() bool { return !strings.Contains(must(t, "ps"), name) })
	if got := must(t, "inspect", name); !strings.Contains(got, `"oomKilled": true`) {
		t.Errorf("inspect = %s", got)
	}
}

func TestProcessLimit(t *testing.T) {
	t.Parallel()
	r := sh(t, "sleep 0.2; for i in 1 2 3 4 5 6 7 8; do sleep 1 & done; wait", "--pids-limit", "2")
	if !strings.Contains(r.stderr, "can't fork") {
		t.Errorf("starting too many processes succeeded: %+v", r)
	}
}

func TestProcessorLimit(t *testing.T) {
	t.Parallel()
	name := background(t, "while :; do :; done", "--cpus", "0.2")
	time.Sleep(500 * time.Millisecond)
	for line := range strings.Lines(must(t, "stats")) {
		fields := strings.Fields(line)
		if len(fields) < 3 || fields[1] != name {
			continue
		}
		var percent float64
		if _, err := fmt.Sscanf(fields[2], "%f%%", &percent); err != nil || percent < 5 || percent > 35 {
			t.Errorf("a container limited to 20%% used %s (%v)", fields[2], err)
		}
		return
	}
	t.Error("stats does not list the container")
}

func TestChangesStayInTheContainer(t *testing.T) {
	t.Parallel()
	// Only Alpine has this file, so the script cannot hurt any other system.
	if r := sh(t, "rm /etc/alpine-release && echo x >/tmp/capsule-new; ls /etc/alpine-release 2>/dev/null"); r.stdout != "" {
		t.Errorf("a deleted file is still there: %+v", r)
	}
	if r := sh(t, "test -f /etc/alpine-release && ! test -e /tmp/capsule-new && echo clean"); r.stdout != "clean\n" {
		t.Errorf("one container changed the image for another: %+v", r)
	}
}

func TestLifecycle(t *testing.T) {
	t.Parallel()
	name := background(t, "echo run >>/tmp/count; wc -l </tmp/count; trap 'echo bye; exit 3' TERM; while :; do sleep 0.1; done")
	eventually(t, "the container prints something", func() bool { return must(t, "logs", name) == "1" })
	if r := capsule(t, "rm", name); r.code == 0 {
		t.Error("rm deleted a running container without -f")
	}
	if r := capsule(t, "start", name); r.code == 0 {
		t.Error("start succeeded for a container that is already running")
	}
	// The script prints its count just before it handles the signal.
	time.Sleep(200 * time.Millisecond)
	must(t, "stop", name)
	var info struct {
		State struct {
			Status   string
			ExitCode int
		}
	}
	if err := json.Unmarshal([]byte(must(t, "inspect", name)), &info); err != nil {
		t.Fatal(err)
	}
	if info.State.Status != "exited" || info.State.ExitCode != 3 {
		t.Errorf("state after stop = %+v", info.State)
	}
	if strings.Contains(must(t, "ps"), name) || !strings.Contains(must(t, "ps", "-a"), name) {
		t.Error("only ps -a should list a stopped container")
	}

	must(t, "start", name)
	eventually(t, "the container has restarted with its files", func() bool { return must(t, "logs", name) == "1\nbye\n2" })
	must(t, "rm", "-f", name)
	if r := capsule(t, "inspect", name); r.code == 0 {
		t.Error("a deleted container still exists")
	}
}

func TestStopKillsStubbornContainer(t *testing.T) {
	t.Parallel()
	name := background(t, "trap '' TERM; while :; do sleep 0.1; done")
	must(t, "stop", "-t", "1", name)
	if got := must(t, "inspect", name); !strings.Contains(got, `"exitCode": 137`) {
		t.Errorf("inspect = %s", got)
	}
}

func TestExec(t *testing.T) {
	t.Parallel()
	name := background(t, "echo secret >/tmp/file; sleep 60", "-e", "A=b", "--memory", "64m")
	eventually(t, "exec sees the container's file", func() bool {
		return capsule(t, "exec", name, "cat", "/tmp/file").stdout == "secret\n"
	})
	if got := must(t, "exec", name, "sh", "-c", "echo $A; grep Seccomp: /proc/self/status"); got != "b\nSeccomp:\t2" {
		t.Errorf("exec = %q", got)
	}
	if r := capsule(t, "exec", name, "sh", "-c", "exit 9"); r.code != 9 {
		t.Errorf("exit code = %d, want 9", r.code)
	}
	if r := capsule(t, "exec", name, "missing"); r.code != 127 {
		t.Errorf("exit code = %d, want 127", r.code)
	}
	if got := must(t, "exec", "-t", "-u", "nobody", name, "sh", "-c", "tty; id -un"); got != "/dev/pts/0\r\nnobody" {
		t.Errorf("exec with a terminal = %q", got)
	}
}

func TestContainerStopsWithItsManager(t *testing.T) {
	t.Parallel()
	cmd := exec.Command(binary, "run", "--name", t.Name(), image, "sleep", "60")
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	running := func() bool { return strings.Contains(must(t, "ps"), t.Name()) }
	eventually(t, "the container runs", running)
	if err := cmd.Process.Signal(unix.SIGKILL); err != nil {
		t.Fatal(err)
	}
	_ = cmd.Wait()
	eventually(t, "the container is gone", func() bool { return !running() })
	must(t, "rm", t.Name())
}

func TestNetwork(t *testing.T) {
	t.Parallel()
	const response = `printf 'HTTP/1.0 200 OK\r\nContent-Length: 5\r\n\r\nhello'`
	name := background(t, `while :; do nc -l -p 80 -e sh -c "read line; `+response+`"; done`, "-p", "127.0.0.1:18080:80")

	client := &http.Client{Transport: &http.Transport{Proxy: nil, DisableKeepAlives: true}, Timeout: 2 * time.Second}
	eventually(t, "the published port answers", func() bool {
		resp, err := client.Get("http://127.0.0.1:18080")
		if err != nil {
			return false
		}
		defer func() { _ = resp.Body.Close() }()
		body, _ := io.ReadAll(resp.Body)
		return string(body) == "hello"
	})

	address := must(t, "exec", name, "hostname", "-i")
	eventually(t, "another container gets an answer", func() bool {
		return sh(t, "wget -qO- -T 2 http://"+address).stdout == "hello"
	})
	if r := sh(t, "ping -c 1 -W 2 172.29.0.1", "-u", "nobody"); r.code != 0 {
		t.Errorf("a user without privileges cannot ping the gateway: %+v", r)
	}
	if r := capsule(t, "run", "--rm", "-p", "127.0.0.1:18080:80", image, "true"); r.code == 0 {
		t.Error("two containers published the same port")
	}
}

func TestInternet(t *testing.T) {
	t.Parallel()
	if os.Getenv("CAPSULE_TEST_INTERNET") == "" {
		t.Skip("set CAPSULE_TEST_INTERNET=1 if this machine can reach the internet directly")
	}
	if r := sh(t, "wget -qO- -T 10 http://example.com"); !strings.Contains(r.stdout, "Example Domain") {
		t.Errorf("no answer from example.com: %+v", r)
	}
}

func TestBuild(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	write := func(name, content string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("input.txt", "one\n")
	write("private.key", "secret")
	write(".dockerignore", "*.key\n")
	write("Dockerfile", `
ARG BASE
FROM $BASE AS work
ARG WHO=nobody
ENV GREETING="hello $WHO"
WORKDIR /src
COPY . .
RUN ls; echo "$GREETING" | cat - input.txt > out.txt
USER nobody
RUN id -un

FROM $BASE AS unused
RUN exit 1

FROM scratch
COPY --from=work --chown=7:8 /src/out.txt /data/
COPY --from=work /bin/busybox /bin/
COPY --from=work /lib/ld-musl* /lib/
ENTRYPOINT ["/bin/busybox"]
CMD ["cat", "/data/out.txt"]
`)
	const name = "capsule-test-build"
	build := func(options ...string) string {
		t.Helper()
		args := append([]string{"build", "-t", name, "--build-arg", "BASE=" + image}, options...)
		return must(t, append(args, dir)...)
	}

	out := build()
	if strings.Contains(out, "private.key") || !strings.Contains(out, "input.txt") || !strings.Contains(out, "\nnobody\n") {
		t.Errorf("first build printed:\n%s", out)
	}
	if got := must(t, "run", "--rm", name); got != "hello nobody\none" {
		t.Errorf("image printed %q", got)
	}
	if got := must(t, "run", "--rm", name, "stat", "-c", "%u:%g", "/data/out.txt"); got != "7:8" {
		t.Errorf("owner = %s, want 7:8", got)
	}

	// Two RUN steps and four COPY steps create layers.
	if n := strings.Count(build(), "cached"); n != 6 {
		t.Errorf("an identical build used the cache %d times, want 6", n)
	}
	write("input.txt", "two\n")
	if n := strings.Count(build(), "cached"); n != 0 {
		t.Errorf("a build with a changed input used the cache %d times, want 0", n)
	}
	build("--build-arg", "WHO=you")
	if got := must(t, "run", "--rm", name); got != "hello you\ntwo" {
		t.Errorf("image printed %q", got)
	}

	write("Dockerfile", "FROM "+image+"\nRUN exit 3\n")
	if r := capsule(t, "build", dir); r.code == 0 || !strings.Contains(r.stderr, "line 2: RUN: the command failed with exit code 3") {
		t.Errorf("a failing step gave %+v", r)
	}
}
