package sandbox

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"

	"golang.org/x/sys/unix"

	"github.com/Luppole/Capsule/internal/cgroup"
	"github.com/Luppole/Capsule/internal/rootpath"
)

const noExec = unix.MS_NOSUID | unix.MS_NODEV | unix.MS_NOEXEC

// systemMounts are the kernel filesystems that programs expect to find.
var systemMounts = []struct {
	fstype, target string
	flags          uintptr
	options        string
}{
	{"proc", "/proc", noExec, ""},
	{"tmpfs", "/dev", unix.MS_NOSUID | unix.MS_STRICTATIME, "mode=755,size=65536k"},
	{"devpts", "/dev/pts", unix.MS_NOSUID | unix.MS_NOEXEC, "newinstance,ptmxmode=0666,mode=0620,gid=5"},
	{"tmpfs", "/dev/shm", noExec, "mode=1777,size=65536k"},
	{"mqueue", "/dev/mqueue", noExec, ""},
	{"sysfs", "/sys", noExec | unix.MS_RDONLY, ""},
}

var devices = []struct {
	name         string
	major, minor uint32
}{{"null", 1, 3}, {"zero", 1, 5}, {"full", 1, 7}, {"random", 1, 8}, {"urandom", 1, 9}, {"tty", 5, 0}}

var deviceLinks = map[string]string{
	"/dev/fd": "/proc/self/fd", "/dev/stdin": "/proc/self/fd/0", "/dev/stdout": "/proc/self/fd/1",
	"/dev/stderr": "/proc/self/fd/2", "/dev/ptmx": "pts/ptmx",
}

// The kernel does not isolate these, so a container could use them to learn
// about the host or to change it.
var (
	maskedPaths = []string{
		"/proc/acpi", "/proc/asound", "/proc/interrupts", "/proc/kcore", "/proc/keys", "/proc/latency_stats",
		"/proc/sched_debug", "/proc/scsi", "/proc/timer_list", "/proc/timer_stats",
		"/sys/devices/virtual/powercap", "/sys/firmware",
	}
	readOnlyPaths = []string{"/proc/bus", "/proc/fs", "/proc/irq", "/proc/sys", "/proc/sysrq-trigger"}
)

// setupFilesystem builds the container's view of the filesystem and makes it
// the root. Every mount disappears with the container's mount namespace.
func setupFilesystem(cfg Config) error {
	// Without this, the mounts below could spread to the host.
	if err := unix.Mount("", "/", "", unix.MS_REC|unix.MS_PRIVATE, ""); err != nil {
		return fmt.Errorf("make mounts private: %w", err)
	}
	if err := cfg.RootFS.Mount(); err != nil {
		return err
	}
	root := cfg.RootFS.Target
	if err := mountSystem(root); err != nil {
		return err
	}
	if err := createDevices(root); err != nil {
		return err
	}
	for _, m := range cfg.Mounts {
		if err := m.mount(root); err != nil {
			return fmt.Errorf("mount %s: %w", m.Target, err)
		}
	}
	if err := pivotRoot(root); err != nil {
		return err
	}
	if err := allowUnprivilegedNetworking(cfg); err != nil {
		return err
	}
	if err := protectKernelFiles(); err != nil {
		return err
	}
	if cfg.ReadOnlyRoot {
		if err := unix.Mount("", "/", "", unix.MS_REMOUNT|unix.MS_BIND|unix.MS_RDONLY|unix.MS_NODEV, ""); err != nil {
			return fmt.Errorf("make the root read-only: %w", err)
		}
	}
	return nil
}

func mountSystem(root string) error {
	for _, m := range systemMounts {
		target, err := mountPoint(root, m.target, true)
		if err != nil {
			return err
		}
		if err := unix.Mount(m.fstype, target, m.fstype, m.flags, m.options); err != nil {
			return fmt.Errorf("mount %s: %w", m.target, err)
		}
	}
	if cgroup.IsV2() {
		target := filepath.Join(root, "/sys/fs/cgroup")
		if err := unix.Mount("cgroup2", target, "cgroup2", noExec|unix.MS_RDONLY, ""); err != nil {
			return fmt.Errorf("mount /sys/fs/cgroup: %w", err)
		}
	}
	return nil
}

func createDevices(root string) error {
	// Without this, the umask would remove the write permission.
	defer unix.Umask(unix.Umask(0))
	dev := filepath.Join(root, "dev")
	for _, d := range devices {
		if err := unix.Mknod(filepath.Join(dev, d.name), unix.S_IFCHR|0o666, int(unix.Mkdev(d.major, d.minor))); err != nil {
			return fmt.Errorf("create /dev/%s: %w", d.name, err)
		}
	}
	for link, target := range deviceLinks {
		if err := os.Symlink(target, filepath.Join(root, link)); err != nil {
			return err
		}
	}
	return nil
}

func (m Mount) mount(root string) error {
	if m.Tmpfs {
		target, err := mountPoint(root, m.Target, true)
		if err != nil {
			return err
		}
		return unix.Mount("tmpfs", target, "tmpfs", unix.MS_NOSUID|unix.MS_NODEV, "mode=1777")
	}
	info, err := os.Stat(m.Source)
	if err != nil {
		return err
	}
	target, err := mountPoint(root, m.Target, info.IsDir())
	if err != nil {
		return err
	}
	if err := unix.Mount(m.Source, target, "", unix.MS_BIND|unix.MS_REC, ""); err != nil {
		return err
	}
	if m.ReadOnly {
		// A plain remount would leave filesystems mounted below it writable.
		attr := &unix.MountAttr{Attr_set: unix.MOUNT_ATTR_RDONLY}
		return unix.MountSetattr(unix.AT_FDCWD, target, unix.AT_RECURSIVE, attr)
	}
	return nil
}

// mountPoint creates an empty file or directory to mount on and returns its
// path on the host.
func mountPoint(root, name string, dir bool) (string, error) {
	target, err := rootpath.Resolve(root, name)
	if err != nil {
		return "", err
	}
	if target == filepath.Clean(root) {
		return "", errors.New("cannot mount over the container's root")
	}
	if dir {
		return target, os.MkdirAll(target, 0o755)
	}
	if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
		return "", err
	}
	f, err := os.OpenFile(target, os.O_CREATE|os.O_RDONLY, 0o644)
	if err != nil {
		return "", err
	}
	return target, f.Close()
}

// pivotRoot swaps the root filesystem and drops the old one. Unlike chroot,
// this leaves no way back.
func pivotRoot(root string) error {
	if err := os.Chdir(root); err != nil {
		return err
	}
	// With "." for both, the old root ends up stacked on top of the new one.
	if err := unix.PivotRoot(".", "."); err != nil {
		return fmt.Errorf("pivot root: %w", err)
	}
	if err := unix.Unmount(".", unix.MNT_DETACH); err != nil {
		return fmt.Errorf("detach the host's filesystem: %w", err)
	}
	return os.Chdir("/")
}

// allowUnprivilegedNetworking lets any user ping and listen on low ports. The
// settings apply only to the container's own network.
func allowUnprivilegedNetworking(cfg Config) error {
	if cfg.HostNetwork {
		return nil
	}
	for name, value := range map[string]string{
		"/proc/sys/net/ipv4/ping_group_range":           "0 2147483647",
		"/proc/sys/net/ipv4/ip_unprivileged_port_start": "0",
	} {
		if err := os.WriteFile(name, []byte(value), 0); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
	}
	return nil
}

func protectKernelFiles() error {
	for _, name := range readOnlyPaths {
		err := unix.Mount(name, name, "", unix.MS_BIND|unix.MS_REC, "")
		if errors.Is(err, unix.ENOENT) {
			continue
		}
		if err == nil {
			err = unix.Mount("", name, "", unix.MS_REMOUNT|unix.MS_BIND|unix.MS_RDONLY|noExec, "")
		}
		if err != nil {
			return fmt.Errorf("protect %s: %w", name, err)
		}
	}
	for _, name := range maskedPaths {
		info, err := os.Stat(name)
		if err != nil {
			continue
		}
		if info.IsDir() {
			err = unix.Mount("tmpfs", name, "tmpfs", unix.MS_RDONLY, "size=0k")
		} else {
			err = unix.Mount("/dev/null", name, "", unix.MS_BIND, "")
		}
		if err != nil {
			return fmt.Errorf("hide %s: %w", name, err)
		}
	}
	return nil
}
