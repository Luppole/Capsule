package netlink

import (
	"bytes"
	"encoding/binary"
	"errors"
	"net"
	"net/netip"
	"os"
	"runtime"
	"testing"

	"golang.org/x/sys/unix"
)

func TestAttributesAreAligned(t *testing.T) {
	m := &message{}
	m.attrString(3, "eth0")
	m.attrUint32(10, 7)
	want := binary.NativeEndian.AppendUint16(nil, 9) // 4 bytes of header, 4 letters and a zero
	want = binary.NativeEndian.AppendUint16(want, 3)
	want = append(want, "eth0\x00\x00\x00\x00"...)
	want = binary.NativeEndian.AppendUint16(want, 8)
	want = binary.NativeEndian.AppendUint16(want, 10)
	want = binary.NativeEndian.AppendUint32(want, 7)
	if !bytes.Equal(m.data, want) {
		t.Errorf("got  %v\nwant %v", m.data, want)
	}
}

func TestParseReply(t *testing.T) {
	reply := func(code int32) []byte {
		b := make([]byte, unix.NLMSG_HDRLEN)
		binary.NativeEndian.PutUint16(b[4:], unix.NLMSG_ERROR)
		return binary.NativeEndian.AppendUint32(b, uint32(code))
	}
	if err := parseReply(reply(0)); err != nil {
		t.Errorf("acknowledgement: %v", err)
	}
	if err := parseReply(reply(-int32(unix.EPERM))); !errors.Is(err, unix.EPERM) {
		t.Errorf("error reply: %v", err)
	}
	if err := parseReply(nil); err == nil {
		t.Error("an empty reply should fail")
	}
}

// TestLinks works in a network namespace of its own, so the host's interfaces
// stay as they are.
func TestLinks(t *testing.T) {
	if os.Geteuid() != 0 {
		t.Skip("network namespaces need root")
	}
	// The thread is never unlocked, so Go discards it along with its namespace.
	runtime.LockOSThread()
	if err := unix.Unshare(unix.CLONE_NEWNET); err != nil {
		t.Fatal(err)
	}
	address := netip.MustParsePrefix("10.1.2.1/24")
	for range 2 { // Repeating these is allowed.
		if err := errors.Join(AddBridge("br0"), AddAddress("br0", address), SetUp("br0")); err != nil {
			t.Fatal(err)
		}
	}
	if err := AddVeth("cable0", "br0", "cable1", unix.Gettid()); err != nil {
		t.Fatal(err)
	}
	if err := errors.Join(SetUp("cable0"), SetUp("cable1"), AddDefaultRoute(netip.MustParseAddr("10.1.2.9"))); err != nil {
		t.Fatal(err)
	}
	br, err := net.InterfaceByName("br0")
	if err != nil {
		t.Fatal(err)
	}
	if addrs, err := br.Addrs(); err != nil || len(addrs) == 0 || addrs[0].String() != address.String() {
		t.Errorf("addresses = %v, %v", addrs, err)
	}
	if err := errors.Join(DeleteLink("cable0"), DeleteLink("cable0")); err != nil {
		t.Error(err)
	}
	if _, err := net.InterfaceByName("cable1"); err == nil {
		t.Error("the other end of a deleted cable still exists")
	}
}
