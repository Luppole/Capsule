package sandbox

import "golang.org/x/sys/unix"

const (
	nativeArch = unix.AUDIT_ARCH_X86_64
	// foreignCallBit marks calls that use the x32 interface.
	foreignCallBit = 0x40000000
)
