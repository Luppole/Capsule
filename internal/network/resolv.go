package network

import (
	"fmt"
	"net/netip"
	"os"
	"strings"
)

// resolvConfPaths lists where the host's name servers can be found. The first
// one shows the real servers on systems where systemd runs a local one.
var resolvConfPaths = []string{"/run/systemd/resolve/resolv.conf", "/etc/resolv.conf"}

const fallbackServers = "nameserver 1.1.1.1\nnameserver 8.8.8.8\n"

// ResolvConf returns a resolv.conf that works inside a container.
func ResolvConf() string {
	for _, path := range resolvConfPaths {
		data, err := os.ReadFile(path)
		if err != nil {
			continue
		}
		if conf, ok := withoutLocalServers(string(data)); ok {
			return conf
		}
	}
	return fallbackServers
}

// withoutLocalServers removes name servers that listen only on the host's
// loopback, which a container cannot reach. It reports whether any are left.
func withoutLocalServers(conf string) (string, bool) {
	var b strings.Builder
	found := false
	for line := range strings.Lines(conf) {
		fields := strings.Fields(line)
		if len(fields) >= 2 && fields[0] == "nameserver" {
			address, err := netip.ParseAddr(fields[1])
			// Containers have no IPv6 connection.
			if err != nil || address.IsLoopback() || !address.Is4() {
				continue
			}
			found = true
		}
		b.WriteString(line)
	}
	return b.String(), found
}

// Hosts returns a container's /etc/hosts.
func Hosts(hostname string, e *Endpoint) string {
	hosts := "127.0.0.1\tlocalhost\n::1\tlocalhost ip6-localhost ip6-loopback\n"
	address := "127.0.1.1"
	if e != nil {
		address = e.Address.Addr().String()
	}
	return hosts + fmt.Sprintf("%s\t%s\n", address, hostname)
}
