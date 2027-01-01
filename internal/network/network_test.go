package network

import (
	"fmt"
	"io"
	"net"
	"net/netip"
	"strings"
	"testing"
)

func TestReserveSkipsUsedAddresses(t *testing.T) {
	n := &Network{dir: t.TempDir()}
	id := strings.Repeat("a", 32)
	first, err := n.Reserve(id)
	if err != nil {
		t.Fatal(err)
	}
	second, err := n.Reserve(id)
	if err != nil {
		t.Fatal(err)
	}
	if first.Address.String() != "172.29.0.2/16" || second.Address.String() != "172.29.0.3/16" {
		t.Errorf("addresses = %s and %s", first.Address, second.Address)
	}
	first.release()
	if third, err := n.Reserve(id); err != nil || third.Address != first.Address {
		t.Errorf("a released address was not reused: %v, %v", third, err)
	}
	if len(first.cable) > 15 {
		t.Errorf("interface name %q is longer than the kernel allows", first.cable)
	}
}

func TestWithoutLocalServers(t *testing.T) {
	conf, ok := withoutLocalServers("# host\nnameserver 127.0.0.53\nnameserver fe80::1%eth0\nnameserver 10.0.0.1\nsearch lan\n")
	if want := "# host\nnameserver 10.0.0.1\nsearch lan\n"; conf != want || !ok {
		t.Errorf("got %q, %v", conf, ok)
	}
	if _, ok := withoutLocalServers("nameserver 127.0.0.1\n"); ok {
		t.Error("a file with only local servers should be rejected")
	}
}

func TestParsePort(t *testing.T) {
	for in, want := range map[string]Port{
		"8080:80":           {Host: 8080, Container: 80},
		"8080:80/tcp":       {Host: 8080, Container: 80},
		"127.0.0.1:8080:80": {HostIP: "127.0.0.1", Host: 8080, Container: 80},
		"[::1]:8080:80":     {HostIP: "::1", Host: 8080, Container: 80},
	} {
		if got, err := ParsePort(in); err != nil || got != want {
			t.Errorf("ParsePort(%q) = %+v, %v", in, got, err)
		}
	}
	for _, in := range []string{"", "80", "0:80", "80:99999", "x:80", "host:80:80", "53:53/udp"} {
		if got, err := ParsePort(in); err == nil {
			t.Errorf("ParsePort(%q) = %+v, want an error", in, got)
		}
	}
}

func TestPublishKeepsHalfClosedConnections(t *testing.T) {
	server, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = server.Close() }()
	go func() {
		conn, err := server.Accept()
		if err != nil {
			return
		}
		// This answers only after the client has finished sending.
		request, _ := io.ReadAll(conn)
		_, _ = fmt.Fprintf(conn, "got %s", request)
		_ = conn.Close()
	}()

	free, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	host := netip.MustParseAddrPort(free.Addr().String())
	_ = free.Close()
	target := netip.MustParseAddrPort(server.Addr().String())
	ports := []Port{{HostIP: "127.0.0.1", Host: host.Port(), Container: target.Port()}}
	stop, err := Publish(ports, target.Addr())
	if err != nil {
		t.Fatal(err)
	}
	defer stop()
	if _, err := Publish(ports, target.Addr()); err == nil {
		t.Error("publishing a busy port should fail")
	}

	conn, err := net.Dial("tcp", host.String())
	if err != nil {
		t.Fatal(err)
	}
	_, _ = io.WriteString(conn, "ping")
	_ = conn.(*net.TCPConn).CloseWrite()
	if answer, err := io.ReadAll(conn); err != nil || string(answer) != "got ping" {
		t.Errorf("answer = %q, %v", answer, err)
	}
}
