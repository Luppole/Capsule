// Package network gives containers an address and a way to reach the internet.
//
// Every container is plugged into one bridge, which works like a switch. The
// host forwards their traffic and hides it behind its own address.
package network

import (
	"errors"
	"fmt"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/Luppole/Capsule/internal/lock"
	"github.com/Luppole/Capsule/internal/netlink"
)

const (
	bridgeName    = "capsule0"
	interfaceName = "eth0"
)

var (
	subnet  = netip.MustParsePrefix("172.29.0.0/16")
	gateway = subnet.Addr().Next()
)

// Endpoint is a container's place on the network.
type Endpoint struct {
	Address netip.Prefix `json:"address"`
	Gateway netip.Addr   `json:"gateway"`

	cable   string
	release func()
}

// Network manages the shared bridge. Its directory holds lock files.
type Network struct{ dir string }

// New returns the machine's network. There is one bridge even when containers
// are stored in several places, so the locks are not stored with them.
func New() *Network { return &Network{dir: "/run/capsule"} }

// Reserve picks a free address for a container. The address stays reserved
// until Close, or until this process ends.
func (n *Network) Reserve(containerID string) (*Endpoint, error) {
	if err := os.MkdirAll(n.dir, 0o700); err != nil {
		return nil, err
	}
	for ip := gateway.Next(); subnet.Contains(ip.Next()); ip = ip.Next() {
		release, err := lock.TryExclusive(filepath.Join(n.dir, ip.String()+".lock"))
		if errors.Is(err, lock.ErrHeld) {
			continue
		}
		if err != nil {
			return nil, err
		}
		return &Endpoint{
			Address: netip.PrefixFrom(ip, subnet.Bits()),
			Gateway: gateway,
			cable:   "cap" + containerID[:12],
			release: release,
		}, nil
	}
	return nil, errors.New("every container address is in use")
}

// Connect plugs the network of process pid into the bridge.
func (n *Network) Connect(e *Endpoint, pid int) error {
	if err := n.setupHost(); err != nil {
		return fmt.Errorf("set up the network: %w", err)
	}
	if err := netlink.AddVeth(e.cable, bridgeName, interfaceName, pid); err != nil {
		return err
	}
	return netlink.SetUp(e.cable)
}

// Close unplugs the container and gives its address back.
func (e *Endpoint) Close() error {
	defer e.release()
	return netlink.DeleteLink(e.cable)
}

// Configure sets up the container's side. It runs inside the container.
func (e *Endpoint) Configure() error {
	if err := netlink.AddAddress(interfaceName, e.Address); err != nil {
		return err
	}
	if err := netlink.SetUp(interfaceName); err != nil {
		return err
	}
	return netlink.AddDefaultRoute(e.Gateway)
}

// setupHost creates the bridge and the forwarding rules. Repeating it changes
// nothing, so it also repairs rules that a firewall reload has removed.
func (n *Network) setupHost() error {
	release, err := lock.Exclusive(filepath.Join(n.dir, "setup.lock"))
	if err != nil {
		return err
	}
	defer release()
	if err := netlink.AddBridge(bridgeName); err != nil {
		return err
	}
	if err := netlink.AddAddress(bridgeName, netip.PrefixFrom(gateway, subnet.Bits())); err != nil {
		return err
	}
	if err := netlink.SetUp(bridgeName); err != nil {
		return err
	}
	if err := os.WriteFile("/proc/sys/net/ipv4/ip_forward", []byte("1"), 0); err != nil {
		return err
	}
	for _, rule := range []struct{ table, chain, match string }{
		{"nat", "POSTROUTING", "-s " + subnet.String() + " ! -o " + bridgeName + " -j MASQUERADE"},
		{"filter", "FORWARD", "-i " + bridgeName + " -j ACCEPT"},
		{"filter", "FORWARD", "-o " + bridgeName + " -m conntrack --ctstate RELATED,ESTABLISHED -j ACCEPT"},
	} {
		match := strings.Fields(rule.match)
		if iptables(append([]string{"-t", rule.table, "-C", rule.chain}, match...)) == nil {
			continue
		}
		// Inserting puts the rule ahead of any that would block the traffic.
		if err := iptables(append([]string{"-t", rule.table, "-I", rule.chain}, match...)); err != nil {
			return err
		}
	}
	return nil
}

func iptables(args []string) error {
	out, err := exec.Command("iptables", append([]string{"-w"}, args...)...).CombinedOutput()
	if errors.Is(err, exec.ErrNotFound) {
		return errors.New("iptables is not installed. Install it, or use --network none or --network host")
	}
	if err != nil {
		return fmt.Errorf("iptables: %s", strings.TrimSpace(string(out)))
	}
	return nil
}
