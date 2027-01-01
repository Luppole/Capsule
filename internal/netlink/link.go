package netlink

import (
	"errors"
	"fmt"
	"net"
	"net/netip"

	"golang.org/x/sys/unix"
)

// vethPeer is VETH_INFO_PEER from linux/veth.h.
const vethPeer = 1

const create = unix.NLM_F_CREATE | unix.NLM_F_EXCL

// bridgeMAC is a fixed, locally administered address. Otherwise a bridge takes
// its address from whatever is plugged in, and connections stall on a change.
var bridgeMAC = []byte{0x02, 0xca, 0x95, 0x00, 0x00, 0x01}

// AddBridge creates a virtual switch. It is fine if the bridge already exists.
func AddBridge(name string) error {
	m := newMessage(unix.RTM_NEWLINK, create).link(0, 0, 0).attrString(unix.IFLA_IFNAME, name).attr(unix.IFLA_ADDRESS, bridgeMAC)
	m.nest(unix.IFLA_LINKINFO, func() { m.attrString(unix.IFLA_INFO_KIND, "bridge") })
	if err := m.send(); err != nil && !errors.Is(err, unix.EEXIST) {
		return fmt.Errorf("create bridge %s: %w", name, err)
	}
	return nil
}

// AddVeth creates a virtual cable. One end stays here as host, plugged into
// the bridge, and the other appears as peer in the network of process pid.
func AddVeth(host, bridge, peer string, pid int) error {
	sw, err := net.InterfaceByName(bridge)
	if err != nil {
		return err
	}
	m := newMessage(unix.RTM_NEWLINK, create).link(0, 0, 0)
	m.attrString(unix.IFLA_IFNAME, host)
	m.attrUint32(unix.IFLA_MASTER, uint32(sw.Index))
	m.nest(unix.IFLA_LINKINFO, func() {
		m.attrString(unix.IFLA_INFO_KIND, "veth")
		m.nest(unix.IFLA_INFO_DATA, func() {
			m.nest(vethPeer, func() {
				m.link(0, 0, 0).attrString(unix.IFLA_IFNAME, peer)
				m.attrUint32(unix.IFLA_NET_NS_PID, uint32(pid))
			})
		})
	})
	if err := m.send(); err != nil {
		return fmt.Errorf("create network cable %s: %w", host, err)
	}
	return nil
}

// DeleteLink removes an interface, and ignores one that is already gone.
func DeleteLink(name string) error {
	link, err := net.InterfaceByName(name)
	if err != nil {
		return nil
	}
	err = newMessage(unix.RTM_DELLINK, 0).link(link.Index, 0, 0).send()
	if err != nil && !errors.Is(err, unix.ENODEV) {
		return fmt.Errorf("delete %s: %w", name, err)
	}
	return nil
}

// SetUp turns an interface on.
func SetUp(name string) error {
	link, err := net.InterfaceByName(name)
	if err != nil {
		return err
	}
	if err := newMessage(unix.RTM_NEWLINK, 0).link(link.Index, unix.IFF_UP, unix.IFF_UP).send(); err != nil {
		return fmt.Errorf("turn on %s: %w", name, err)
	}
	return nil
}

// AddAddress gives an interface an IPv4 address. It is fine if the interface
// already has it.
func AddAddress(name string, address netip.Prefix) error {
	link, err := net.InterfaceByName(name)
	if err != nil {
		return err
	}
	ip := address.Addr().As4()
	m := newMessage(unix.RTM_NEWADDR, create)
	m.bytes(unix.AF_INET, byte(address.Bits()), 0, unix.RT_SCOPE_UNIVERSE).uint32(uint32(link.Index))
	m.attr(unix.IFA_LOCAL, ip[:]).attr(unix.IFA_ADDRESS, ip[:])
	if err := m.send(); err != nil && !errors.Is(err, unix.EEXIST) {
		return fmt.Errorf("give %s the address %s: %w", name, address, err)
	}
	return nil
}

// AddDefaultRoute sends all other traffic to an IPv4 gateway.
func AddDefaultRoute(gateway netip.Addr) error {
	ip := gateway.As4()
	m := newMessage(unix.RTM_NEWROUTE, create)
	// The zeros are the destination and source lengths, which match everything.
	m.bytes(unix.AF_INET, 0, 0, 0, unix.RT_TABLE_MAIN, unix.RTPROT_BOOT, unix.RT_SCOPE_UNIVERSE, unix.RTN_UNICAST).uint32(0)
	m.attr(unix.RTA_GATEWAY, ip[:])
	if err := m.send(); err != nil {
		return fmt.Errorf("add default route through %s: %w", gateway, err)
	}
	return nil
}
