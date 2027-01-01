package rtc

import (
	"net"
	"strconv"
	"testing"
	"time"

	"github.com/pion/turn/v5"
)

func startRelay(t *testing.T) *relay {
	t.Helper()
	r, err := newRelay("127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = r.server.Close() })
	return r
}

// relayClient connects like a browser or agent does, over UDP or TCP.
func relayClient(t *testing.T, r *relay, network, username, password string) *turn.Client {
	t.Helper()
	address := net.JoinHostPort("127.0.0.1", strconv.Itoa(r.port))
	var conn net.PacketConn
	if network == "tcp" {
		stream, err := net.Dial("tcp", address)
		if err != nil {
			t.Fatal(err)
		}
		conn = turn.NewSTUNConn(stream)
	} else {
		var err error
		if conn, err = net.ListenPacket("udp4", "127.0.0.1:0"); err != nil {
			t.Fatal(err)
		}
	}
	client, err := turn.NewClient(&turn.ClientConfig{STUNServerAddr: address, TURNServerAddr: address, Username: username, Password: password, Conn: conn})
	if err != nil {
		t.Fatal(err)
	}
	if err := client.Listen(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { client.Close(); _ = conn.Close() })
	return client
}

func allocate(t *testing.T, r *relay, network, username, password string) net.PacketConn {
	t.Helper()
	conn, err := relayClient(t, r, network, username, password).Allocate()
	if err != nil {
		t.Fatal(err)
	}
	return conn
}

// reaches reports whether a packet from one allocation arrives at the other.
func reaches(t *testing.T, from, to net.PacketConn) bool {
	t.Helper()
	// Both ends allow each other first, as WebRTC does. What that sends may arrive too.
	_, _ = to.WriteTo([]byte("hi"), from.LocalAddr())
	if _, err := from.WriteTo([]byte("picture"), to.LocalAddr()); err != nil {
		return false
	}
	_ = to.SetReadDeadline(time.Now().Add(500 * time.Millisecond))
	buffer := make([]byte, 100)
	for {
		n, sender, err := to.ReadFrom(buffer)
		if err != nil {
			return false
		}
		if string(buffer[:n]) == "picture" && sender.String() == from.LocalAddr().String() {
			return true
		}
	}
}

func TestRelay_TellsClientsTheirAddress(t *testing.T) {
	r := startRelay(t)
	client := relayClient(t, r, "udp", "", "")
	seen, err := client.SendBindingRequest()
	if err != nil || !seen.(*net.UDPAddr).IP.IsLoopback() {
		t.Fatalf("got %v, %v", seen, err)
	}
}

func TestRelay_ConnectsTheTwoSidesOfOneIntroduction(t *testing.T) {
	r := startRelay(t)
	password := r.admit("viewer-1")
	if again := r.admit("viewer-1"); again != password {
		t.Fatal("a second introduction changed the password")
	}
	agent, viewer := allocate(t, r, "udp", "viewer-1", password), allocate(t, r, "tcp", "viewer-1", password)
	if !reaches(t, agent, viewer) || !reaches(t, viewer, agent) {
		t.Fatal("the two sides cannot reach each other")
	}
}

func TestRelay_KeepsIntroductionsApart(t *testing.T) {
	r := startRelay(t)
	one := allocate(t, r, "udp", "viewer-1", r.admit("viewer-1"))
	two := allocate(t, r, "udp", "viewer-2", r.admit("viewer-2"))
	if reaches(t, one, two) {
		t.Fatal("a packet crossed between two sessions")
	}
}

// Otherwise anyone with a link could use the relay to reach the server's own network.
func TestRelay_ReachesNothingElse(t *testing.T) {
	r := startRelay(t)
	outside, err := net.ListenPacket("udp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer outside.Close()
	conn := allocate(t, r, "udp", "viewer-1", r.admit("viewer-1"))
	_, _ = conn.WriteTo([]byte("picture"), outside.LocalAddr())
	_ = outside.SetReadDeadline(time.Now().Add(300 * time.Millisecond))
	if _, _, err := outside.ReadFrom(make([]byte, 100)); err == nil {
		t.Fatal("the relay sent a packet outside")
	}
}

func TestRelay_RefusesStrangersAndStopsWhenAViewerLeaves(t *testing.T) {
	r := startRelay(t)
	password := r.admit("viewer-1")
	for name, login := range map[string][2]string{"wrong password": {"viewer-1", "guess"}, "unknown name": {"viewer-9", password}} {
		if _, err := relayClient(t, r, "udp", login[0], login[1]).Allocate(); err == nil {
			t.Errorf("%s was accepted", name)
		}
	}
	agent, viewer := allocate(t, r, "udp", "viewer-1", password), allocate(t, r, "udp", "viewer-1", password)
	if !reaches(t, agent, viewer) {
		t.Fatal("no connection to cut")
	}
	r.dismiss("viewer-1")
	if r.access("viewer-1") != nil {
		t.Error("the relay still gives out access")
	}
	if reaches(t, agent, viewer) {
		t.Error("the relay still works after the viewer left")
	}
	if _, err := relayClient(t, r, "udp", "viewer-1", password).Allocate(); err == nil {
		t.Error("the old password still works")
	}
}

func TestRelay_LimitsOneIntroduction(t *testing.T) {
	r := startRelay(t)
	r.admit("viewer-1")
	for range maxRelayPorts {
		if _, _, err := r.AllocatePacketConn(turn.AllocateListenerConfig{UserID: "viewer-1"}); err != nil {
			t.Fatal(err)
		}
	}
	if _, _, err := r.AllocatePacketConn(turn.AllocateListenerConfig{UserID: "viewer-1"}); err == nil {
		t.Fatal("no limit")
	}
}

// Browsers ignore addresses with a port below 1024.
func TestRelay_UsesPortsThatBrowsersAccept(t *testing.T) {
	r := startRelay(t)
	r.admit("viewer-1")
	for _, last := range []int{0, 65535} {
		if last != 0 {
			r.last = last
		}
		_, address, err := r.AllocatePacketConn(turn.AllocateListenerConfig{UserID: "viewer-1"})
		if err != nil {
			t.Fatal(err)
		}
		if port := address.(*net.UDPAddr).Port; port < firstRelayPort || port > 65535 {
			t.Errorf("port %d", port)
		}
	}
}
