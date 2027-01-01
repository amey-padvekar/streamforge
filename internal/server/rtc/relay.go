package rtc

import (
	"crypto/rand"
	"errors"
	"fmt"
	"maps"
	"net"
	"slices"
	"sync"
	"time"

	"github.com/pion/turn/v5"

	"streamforge/internal/protocol"
)

const (
	relayRealm     = "streamforge"
	maxRelayPorts  = 32 // For one introduction. Each side takes one per network and transport.
	relayQueue     = 512
	firstRelayPort = 49152
)

// relayIP is where relayed packets seem to come from. It is reserved for documentation, so it is never a real computer.
var relayIP = net.IPv4(192, 0, 2, 1)

// relay is a TURN server for private sessions. It tells clients their public address, and passes
// encrypted packets on when two sides cannot reach each other. Packets only travel in memory between
// the two sides of one introduction, so the relay cannot be used to reach anything else.
type relay struct {
	port   int
	server *turn.Server

	mu     sync.Mutex
	guests map[string]*guest // By viewer ID.
	last   int
}

type guest struct {
	password string
	ports    map[int]*relayPort
}

// newRelay listens on one port, over UDP and TCP.
func newRelay(address string) (*relay, error) {
	udp, err := net.ListenPacket("udp", address)
	if err != nil {
		return nil, err
	}
	port := udp.LocalAddr().(*net.UDPAddr).Port
	host, _, err := net.SplitHostPort(address)
	if err != nil {
		_ = udp.Close()
		return nil, err
	}
	tcp, err := net.Listen("tcp", net.JoinHostPort(host, fmt.Sprint(port)))
	if err != nil {
		_ = udp.Close()
		return nil, err
	}
	r := &relay{port: port, guests: make(map[string]*guest)}
	r.server, err = turn.NewServer(turn.ServerConfig{
		Realm:             relayRealm,
		AuthHandler:       r.authenticate,
		PacketConnConfigs: []turn.PacketConnConfig{{PacketConn: udp, RelayAddressGenerator: r}},
		ListenerConfigs:   []turn.ListenerConfig{{Listener: tcp, RelayAddressGenerator: r}},
	})
	if err != nil {
		_ = udp.Close()
		_ = tcp.Close()
		return nil, err
	}
	return r, nil
}

// admit lets both sides of an introduction in until dismiss. It returns their password.
func (r *relay) admit(viewerID string) string {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.guests[viewerID] == nil {
		r.guests[viewerID] = &guest{password: rand.Text(), ports: make(map[int]*relayPort)}
	}
	return r.guests[viewerID].password
}

// dismiss ends everything that was relayed for an introduction.
func (r *relay) dismiss(viewerID string) {
	r.mu.Lock()
	var ports []*relayPort
	if g := r.guests[viewerID]; g != nil {
		ports = slices.Collect(maps.Values(g.ports))
	}
	delete(r.guests, viewerID)
	r.mu.Unlock()
	for _, port := range ports {
		_ = port.Close()
	}
}

// access returns nil for viewers that were not admitted, or have left.
func (r *relay) access(viewerID string) *protocol.RelayAccess {
	r.mu.Lock()
	defer r.mu.Unlock()
	g := r.guests[viewerID]
	if g == nil {
		return nil
	}
	return &protocol.RelayAccess{Port: r.port, Username: viewerID, Password: g.password}
}

func (r *relay) authenticate(request *turn.RequestAttributes) (string, []byte, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	g := r.guests[request.Username]
	if g == nil {
		return "", nil, false
	}
	return request.Username, turn.GenerateAuthKey(request.Username, relayRealm, g.password), true
}

// Validate is part of turn.RelayAddressGenerator.
func (r *relay) Validate() error { return nil }

// AllocatePacketConn is part of turn.RelayAddressGenerator.
func (r *relay) AllocatePacketConn(config turn.AllocateListenerConfig) (net.PacketConn, net.Addr, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	g := r.guests[config.UserID]
	if g == nil {
		return nil, nil, errors.New("the viewer has left")
	}
	if len(g.ports) >= maxRelayPorts {
		return nil, nil, errors.New("too many relayed connections for one viewer")
	}
	// Port numbers only have to be unique for one guest, so reusing them after a full circle is harmless.
	for {
		if r.last++; r.last < firstRelayPort || r.last > 65535 {
			r.last = firstRelayPort
		}
		if g.ports[r.last] == nil {
			break
		}
	}
	port := &relayPort{relay: r, guest: g, address: &net.UDPAddr{IP: relayIP, Port: r.last}, packets: make(chan relayPacket, relayQueue), closed: make(chan struct{})}
	g.ports[r.last] = port
	return port, port.address, nil
}

// AllocateListener is part of turn.RelayAddressGenerator. WebRTC does not need it.
func (r *relay) AllocateListener(turn.AllocateListenerConfig) (net.Listener, net.Addr, error) {
	return nil, nil, errors.ErrUnsupported
}

// AllocateConn is part of turn.RelayAddressGenerator. WebRTC does not need it.
func (r *relay) AllocateConn(turn.AllocateConnConfig) (net.Conn, error) {
	return nil, errors.ErrUnsupported
}

type relayPacket struct {
	data []byte
	from net.Addr
}

// relayPort is one side's end of the relay.
type relayPort struct {
	relay   *relay
	guest   *guest
	address *net.UDPAddr
	packets chan relayPacket
	closed  chan struct{}
	once    sync.Once
}

func (p *relayPort) ReadFrom(buffer []byte) (int, net.Addr, error) {
	select {
	case packet := <-p.packets:
		return copy(buffer, packet.data), packet.from, nil
	case <-p.closed:
		return 0, nil, net.ErrClosed
	}
}

// WriteTo loses packets for unknown addresses and full queues, as a real network does.
func (p *relayPort) WriteTo(data []byte, to net.Addr) (int, error) {
	address, ok := to.(*net.UDPAddr)
	if !ok || !address.IP.Equal(relayIP) {
		return len(data), nil
	}
	p.relay.mu.Lock()
	other := p.guest.ports[address.Port]
	p.relay.mu.Unlock()
	if other != nil {
		select {
		case other.packets <- relayPacket{append([]byte(nil), data...), p.address}:
		default:
		}
	}
	return len(data), nil
}

func (p *relayPort) Close() error {
	p.once.Do(func() {
		close(p.closed)
		p.relay.mu.Lock()
		delete(p.guest.ports, p.address.Port)
		p.relay.mu.Unlock()
	})
	return nil
}

func (p *relayPort) LocalAddr() net.Addr              { return p.address }
func (p *relayPort) SetDeadline(time.Time) error      { return nil }
func (p *relayPort) SetReadDeadline(time.Time) error  { return nil }
func (p *relayPort) SetWriteDeadline(time.Time) error { return nil }
