// Package netlink configures network interfaces by talking to the kernel
// directly, so that Capsule does not need the "ip" program.
package netlink

import (
	"encoding/binary"
	"fmt"

	"golang.org/x/sys/unix"
)

// message builds a netlink request: a fixed header, a structure that depends
// on the request, and then a list of attributes.
type message struct{ data []byte }

func newMessage(kind, flags uint16) *message {
	m := &message{data: make([]byte, unix.NLMSG_HDRLEN)}
	binary.NativeEndian.PutUint16(m.data[4:], kind)
	binary.NativeEndian.PutUint16(m.data[6:], unix.NLM_F_REQUEST|unix.NLM_F_ACK|flags)
	return m
}

func (m *message) bytes(b ...byte) *message { m.data = append(m.data, b...); return m }

func (m *message) uint32(v uint32) *message {
	m.data = binary.NativeEndian.AppendUint32(m.data, v)
	return m
}

// link appends a struct ifinfomsg.
func (m *message) link(index int, flags, change uint32) *message {
	return m.bytes(unix.AF_UNSPEC, 0, 0, 0).uint32(uint32(index)).uint32(flags).uint32(change)
}

func (m *message) attr(kind uint16, value []byte) *message {
	return m.nest(kind, func() { m.bytes(value...) })
}

func (m *message) attrString(kind uint16, value string) *message {
	return m.attr(kind, append([]byte(value), 0))
}

func (m *message) attrUint32(kind uint16, value uint32) {
	m.attr(kind, binary.NativeEndian.AppendUint32(nil, value))
}

// nest appends an attribute that contains whatever fill appends.
func (m *message) nest(kind uint16, fill func()) *message {
	start := len(m.data)
	m.bytes(0, 0, 0, 0)
	fill()
	// The length leaves out the padding that aligns the next attribute.
	binary.NativeEndian.PutUint16(m.data[start:], uint16(len(m.data)-start))
	binary.NativeEndian.PutUint16(m.data[start+2:], kind)
	for len(m.data)%unix.NLMSG_ALIGNTO != 0 {
		m.data = append(m.data, 0)
	}
	return m
}

// send delivers the request and waits for the kernel's verdict.
func (m *message) send() error {
	binary.NativeEndian.PutUint32(m.data, uint32(len(m.data)))
	fd, err := unix.Socket(unix.AF_NETLINK, unix.SOCK_RAW|unix.SOCK_CLOEXEC, unix.NETLINK_ROUTE)
	if err != nil {
		return err
	}
	defer func() { _ = unix.Close(fd) }()
	if err := unix.Sendto(fd, m.data, 0, &unix.SockaddrNetlink{Family: unix.AF_NETLINK}); err != nil {
		return err
	}
	reply := make([]byte, 8192)
	n, _, err := unix.Recvfrom(fd, reply, 0)
	if err != nil {
		return err
	}
	return parseReply(reply[:n])
}

// parseReply reads an acknowledgement, which is an error message with code 0.
func parseReply(reply []byte) error {
	if len(reply) < unix.NLMSG_HDRLEN+4 {
		return fmt.Errorf("the kernel sent a short netlink reply (%d bytes)", len(reply))
	}
	if kind := binary.NativeEndian.Uint16(reply[4:]); kind != unix.NLMSG_ERROR {
		return fmt.Errorf("the kernel sent an unexpected netlink reply (type %d)", kind)
	}
	if code := int32(binary.NativeEndian.Uint32(reply[unix.NLMSG_HDRLEN:])); code != 0 {
		return unix.Errno(-code)
	}
	return nil
}
