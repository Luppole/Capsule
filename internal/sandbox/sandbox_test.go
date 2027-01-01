package sandbox

import (
	"os"
	"path/filepath"
	"slices"
	"testing"

	"golang.org/x/sys/unix"
)

func TestCapabilities(t *testing.T) {
	tests := []struct {
		name      string
		add, drop []string
		want      []string
	}{
		{"drop all but one", []string{"cap_net_admin"}, []string{"ALL"}, []string{"NET_ADMIN"}},
		{"defaults", nil, nil, defaultCapabilities},
	}
	for _, tt := range tests {
		got, err := Capabilities(tt.add, tt.drop)
		if err != nil || !slices.Equal(got, tt.want) {
			t.Errorf("%s: %v, %v; want %v", tt.name, got, err, tt.want)
		}
	}
	if slices.Contains(defaultCapabilities, "MKNOD") {
		t.Error("MKNOD must not be a default, because there is no device filter")
	}
	if _, err := Capabilities([]string{"FLY"}, nil); err == nil {
		t.Error("an unknown capability should fail")
	}
}

// run interprets a filter for one call, like the kernel does.
func run(t *testing.T, filter []unix.SockFilter, arch, call, arg0 uint32) uint32 {
	t.Helper()
	data := map[uint32]uint32{offsetArch: arch, offsetCall: call, offsetArg0: arg0}
	var acc uint32
	for pc := 0; pc < len(filter); pc++ {
		ins := filter[pc]
		matched := false
		switch ins.Code {
		case loadWord:
			acc = data[ins.K]
			continue
		case ret:
			return ins.K
		case jumpEq:
			matched = acc == ins.K
		case jumpGe:
			matched = acc >= ins.K
		case jumpSet:
			matched = acc&ins.K != 0
		default:
			t.Fatalf("unexpected instruction %#x", ins.Code)
		}
		if matched {
			pc += int(ins.Jt)
		} else {
			pc += int(ins.Jf)
		}
	}
	t.Fatal("the filter ended without a decision")
	return 0
}

func TestSeccompFilter(t *testing.T) {
	const (
		allow = uint32(unix.SECCOMP_RET_ALLOW)
		eperm = unix.SECCOMP_RET_ERRNO | uint32(unix.EPERM)
		nosys = unix.SECCOMP_RET_ERRNO | uint32(unix.ENOSYS)
	)
	admin := []string{"SYS_ADMIN"}
	tests := []struct {
		name       string
		caps       []string
		call, arg0 uint32
		want       uint32
	}{
		{"read", nil, unix.SYS_READ, 0, allow},
		{"mount", nil, unix.SYS_MOUNT, 0, eperm},
		{"mount with SYS_ADMIN", admin, unix.SYS_MOUNT, 0, allow},
		{"keyctl with SYS_ADMIN", admin, unix.SYS_KEYCTL, 0, eperm},
		{"fork", nil, unix.SYS_CLONE, uint32(unix.SIGCHLD), allow},
		{"new user namespace", nil, unix.SYS_CLONE, unix.CLONE_NEWUSER, eperm},
		{"new user namespace with SYS_ADMIN", admin, unix.SYS_CLONE, unix.CLONE_NEWUSER, allow},
		{"clone3", nil, unix.SYS_CLONE3, 0, nosys},
	}
	for _, tt := range tests {
		if got := run(t, seccompFilter(tt.caps), nativeArch, tt.call, tt.arg0); got != tt.want {
			t.Errorf("%s: %#x, want %#x", tt.name, got, tt.want)
		}
	}
	if got := run(t, seccompFilter(nil), nativeArch+1, unix.SYS_READ, 0); got != unix.SECCOMP_RET_KILL_PROCESS {
		t.Errorf("foreign architecture: %#x", got)
	}
}

func TestLookupUser(t *testing.T) {
	dir := t.TempDir()
	passwd, group := filepath.Join(dir, "passwd"), filepath.Join(dir, "group")
	if err := os.WriteFile(passwd, []byte("root:x:0:0:root:/root:/bin/sh\nbroken line\napp:x:1000:1001:App:/home/app:/bin/sh\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(group, []byte("root:x:0:\napp:x:1001:\nvideo:x:44:app,other\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	tests := []struct {
		spec string
		want identity
	}{
		{"", identity{uid: 0, gid: 0, home: "/root"}},
		{"app", identity{uid: 1000, gid: 1001, groups: []int{44}, home: "/home/app"}},
		{"1000", identity{uid: 1000, gid: 1001, groups: []int{44}, home: "/home/app"}},
		{"app:video", identity{uid: 1000, gid: 44, home: "/home/app"}},
		{"4242:77", identity{uid: 4242, gid: 77, home: "/"}},
	}
	for _, tt := range tests {
		got, err := lookupUser(tt.spec, passwd, group)
		if err != nil {
			t.Errorf("%q: %v", tt.spec, err)
			continue
		}
		if got.uid != tt.want.uid || got.gid != tt.want.gid || got.home != tt.want.home || !slices.Equal(got.groups, tt.want.groups) {
			t.Errorf("%q: %+v, want %+v", tt.spec, got, tt.want)
		}
	}
	for _, spec := range []string{"ghost", "app:ghosts", "-1", "4294967295"} {
		if id, err := lookupUser(spec, passwd, group); err == nil {
			t.Errorf("%q gave %+v, want an error", spec, id)
		}
	}
}

func TestEnvironment(t *testing.T) {
	env := withDefaults([]string{"PATH=/a", "PATH=/b"}, "PATH=/default", "HOME=/root")
	if path, _ := lookupEnv(env, "PATH"); path != "/b" {
		t.Errorf("PATH = %q, want the last value", path)
	}
	if home, _ := lookupEnv(env, "HOME"); home != "/root" {
		t.Errorf("HOME = %q", home)
	}
}
