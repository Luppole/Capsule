package sandbox

import (
	"fmt"
	"slices"
	"unsafe"

	"golang.org/x/sys/unix"
)

// deniedCalls lists system calls that containers have no reason to make. Each
// group is allowed again when the container gets the capability that guards it.
// The kernel would refuse most of them anyway, but the filter also keeps
// containers away from any bugs in that code.
var deniedCalls = []struct {
	unless string
	calls  []uint32
}{
	{"SYS_ADMIN", []uint32{
		unix.SYS_MOUNT, unix.SYS_UMOUNT2, unix.SYS_PIVOT_ROOT, unix.SYS_MOVE_MOUNT, unix.SYS_OPEN_TREE,
		unix.SYS_FSOPEN, unix.SYS_FSCONFIG, unix.SYS_FSMOUNT, unix.SYS_FSPICK, unix.SYS_MOUNT_SETATTR,
		unix.SYS_SETNS, unix.SYS_UNSHARE, unix.SYS_SWAPON, unix.SYS_SWAPOFF, unix.SYS_QUOTACTL,
		unix.SYS_BPF, unix.SYS_PERF_EVENT_OPEN,
	}},
	{"SYS_MODULE", []uint32{unix.SYS_INIT_MODULE, unix.SYS_FINIT_MODULE, unix.SYS_DELETE_MODULE}},
	{"SYS_BOOT", []uint32{unix.SYS_REBOOT, unix.SYS_KEXEC_LOAD, unix.SYS_KEXEC_FILE_LOAD}},
	{"SYS_TIME", []uint32{unix.SYS_SETTIMEOFDAY, unix.SYS_CLOCK_SETTIME}},
	{"SYS_PACCT", []uint32{unix.SYS_ACCT}},
	{"SYSLOG", []uint32{unix.SYS_SYSLOG}},
	{"DAC_READ_SEARCH", []uint32{unix.SYS_OPEN_BY_HANDLE_AT}},
	{"SYS_PTRACE", []uint32{unix.SYS_KCMP, unix.SYS_PROCESS_VM_READV, unix.SYS_PROCESS_VM_WRITEV}},
	// These have a history of serious kernel bugs, or are not isolated at all.
	{"", []uint32{
		unix.SYS_ADD_KEY, unix.SYS_REQUEST_KEY, unix.SYS_KEYCTL, unix.SYS_USERFAULTFD,
		unix.SYS_IO_URING_SETUP, unix.SYS_IO_URING_ENTER, unix.SYS_IO_URING_REGISTER,
	}},
}

// namespaceFlags are the clone flags that create namespaces.
const namespaceFlags = unix.CLONE_NEWNS | unix.CLONE_NEWUTS | unix.CLONE_NEWIPC | unix.CLONE_NEWUSER |
	unix.CLONE_NEWPID | unix.CLONE_NEWNET | unix.CLONE_NEWCGROUP

// Offsets in the kernel's struct seccomp_data.
const (
	offsetCall = 0
	offsetArch = 4
	offsetArg0 = 16
)

const (
	loadWord = unix.BPF_LD | unix.BPF_W | unix.BPF_ABS
	jumpEq   = unix.BPF_JMP | unix.BPF_JEQ | unix.BPF_K
	jumpGe   = unix.BPF_JMP | unix.BPF_JGE | unix.BPF_K
	jumpSet  = unix.BPF_JMP | unix.BPF_JSET | unix.BPF_K
	ret      = unix.BPF_RET | unix.BPF_K
)

// seccompFilter builds the program that the kernel runs for every system call.
func seccompFilter(capabilities []string) []unix.SockFilter {
	// Each jump skips jt or jf instructions, so "0, 1" reads as "if the test
	// is true, run the next instruction".
	refuse := func(errno uint32) unix.SockFilter {
		return unix.SockFilter{Code: ret, K: unix.SECCOMP_RET_ERRNO | errno}
	}
	filter := []unix.SockFilter{
		// A call from another architecture would use different numbers.
		{Code: loadWord, K: offsetArch},
		{Code: jumpEq, K: nativeArch, Jt: 1, Jf: 0},
		{Code: ret, K: unix.SECCOMP_RET_KILL_PROCESS},
		{Code: loadWord, K: offsetCall},
	}
	if foreignCallBit != 0 {
		filter = append(filter, unix.SockFilter{Code: jumpGe, K: foreignCallBit, Jt: 0, Jf: 1}, refuse(uint32(unix.ENOSYS)))
	}
	for _, group := range deniedCalls {
		if slices.Contains(capabilities, group.unless) {
			continue
		}
		for _, call := range group.calls {
			filter = append(filter, unix.SockFilter{Code: jumpEq, K: call, Jt: 0, Jf: 1}, refuse(uint32(unix.EPERM)))
		}
	}
	if !slices.Contains(capabilities, "SYS_ADMIN") {
		filter = append(filter,
			// clone3 keeps its flags in memory, where a filter cannot look.
			// C libraries fall back to clone when it seems to be missing.
			unix.SockFilter{Code: jumpEq, K: unix.SYS_CLONE3, Jt: 0, Jf: 1}, refuse(uint32(unix.ENOSYS)),
			unix.SockFilter{Code: jumpEq, K: unix.SYS_CLONE, Jt: 0, Jf: 3},
			unix.SockFilter{Code: loadWord, K: offsetArg0},
			unix.SockFilter{Code: jumpSet, K: namespaceFlags, Jt: 0, Jf: 1}, refuse(uint32(unix.EPERM)),
		)
	}
	return append(filter, unix.SockFilter{Code: ret, K: unix.SECCOMP_RET_ALLOW})
}

// applySeccomp installs the filter on the current thread for good.
func applySeccomp(capabilities []string) error {
	filter := seccompFilter(capabilities)
	program := unix.SockFprog{Len: uint16(len(filter)), Filter: &filter[0]}
	_, _, errno := unix.RawSyscall(unix.SYS_SECCOMP, unix.SECCOMP_SET_MODE_FILTER, 0, uintptr(unsafe.Pointer(&program)))
	if errno != 0 {
		return fmt.Errorf("install system call filter: %w", errno)
	}
	return nil
}
