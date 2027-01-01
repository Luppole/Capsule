package network

import (
	"errors"
	"fmt"
	"io"
	"net"
	"net/netip"
	"strconv"
	"strings"
	"time"
)

const dialTimeout = 5 * time.Second

// Port publishes a container's TCP port on the host.
type Port struct {
	// HostIP is empty to listen on every address.
	HostIP    string `json:"hostIP,omitempty"`
	Host      uint16 `json:"host"`
	Container uint16 `json:"container"`
}

func (p Port) String() string {
	host := p.HostIP
	if host == "" {
		host = "*"
	}
	return fmt.Sprintf("%s->%d", net.JoinHostPort(host, strconv.Itoa(int(p.Host))), p.Container)
}

// ParsePort reads "[ip:]host:container[/tcp]".
func ParsePort(s string) (Port, error) {
	invalid := fmt.Errorf("invalid port %q. Use host:container, such as 8080:80", s)
	spec, protocol, hasProtocol := strings.Cut(s, "/")
	if hasProtocol && protocol != "tcp" {
		return Port{}, fmt.Errorf("cannot publish %q, because only TCP ports are supported", s)
	}
	split := strings.LastIndex(spec, ":")
	if split < 0 {
		return Port{}, invalid
	}
	var p Port
	host, container := spec[:split], spec[split+1:]
	if i := strings.LastIndex(host, ":"); i >= 0 {
		ip, err := netip.ParseAddr(strings.Trim(host[:i], "[]"))
		if err != nil {
			return Port{}, invalid
		}
		p.HostIP, host = ip.String(), host[i+1:]
	}
	for _, part := range []struct {
		text string
		to   *uint16
	}{{host, &p.Host}, {container, &p.Container}} {
		n, err := strconv.ParseUint(part.text, 10, 16)
		if err != nil || n == 0 {
			return Port{}, invalid
		}
		*part.to = uint16(n)
	}
	return p, nil
}

// Publish listens on the host for every port and passes connections on to the
// container. Call close to stop listening.
func Publish(ports []Port, to netip.Addr) (closeAll func(), err error) {
	var listeners []net.Listener
	closeAll = func() {
		for _, l := range listeners {
			_ = l.Close()
		}
	}
	for _, p := range ports {
		l, err := net.Listen("tcp", net.JoinHostPort(p.HostIP, strconv.Itoa(int(p.Host))))
		if err != nil {
			closeAll()
			return nil, fmt.Errorf("publish port %d: %w", p.Host, err)
		}
		listeners = append(listeners, l)
		go serve(l, netip.AddrPortFrom(to, p.Container).String())
	}
	return closeAll, nil
}

func serve(l net.Listener, target string) {
	for {
		client, err := l.Accept()
		if errors.Is(err, net.ErrClosed) {
			return
		}
		if err != nil {
			// For example, too many files are open. Waiting gives some time to close.
			time.Sleep(50 * time.Millisecond)
			continue
		}
		go forward(client, target)
	}
}

func forward(client net.Conn, target string) {
	defer func() { _ = client.Close() }()
	server, err := net.DialTimeout("tcp", target, dialTimeout)
	if err != nil {
		return
	}
	defer func() { _ = server.Close() }()
	sent := make(chan struct{})
	go func() {
		defer close(sent)
		pass(server, client)
	}()
	pass(client, server)
	<-sent
}

// pass copies one direction and then closes only that direction, because the
// other side may still have an answer to send.
func pass(to, from net.Conn) {
	_, _ = io.Copy(to, from)
	if c, ok := to.(*net.TCPConn); ok {
		_ = c.CloseWrite()
	}
}
