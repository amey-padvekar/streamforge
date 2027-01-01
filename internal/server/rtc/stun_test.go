package rtc

import (
	"net"
	"testing"
	"time"

	"github.com/pion/stun/v4"
)

func TestServeSTUN_TellsClientsTheirAddress(t *testing.T) {
	server, err := net.ListenPacket("udp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer server.Close()
	go ServeSTUN(server)

	client, err := net.Dial("udp4", server.LocalAddr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	_ = client.SetDeadline(time.Now().Add(2 * time.Second))
	request := stun.MustBuild(stun.TransactionID, stun.BindingRequest)
	for _, packet := range [][]byte{[]byte("noise"), request.Raw[:10], request.Raw} {
		if _, err := client.Write(packet); err != nil {
			t.Fatal(err)
		}
	}

	buffer := make([]byte, 1500)
	n, err := client.Read(buffer)
	if err != nil {
		t.Fatal(err)
	}
	reply := &stun.Message{Raw: buffer[:n]}
	var seen stun.XORMappedAddress
	if err := reply.Decode(); err != nil || reply.TransactionID != request.TransactionID || seen.GetFrom(reply) != nil {
		t.Fatalf("bad reply %v, %v", reply, err)
	}
	if got := seen.String(); got != client.LocalAddr().String() {
		t.Fatalf("server saw %s, want %s", got, client.LocalAddr())
	}
}
