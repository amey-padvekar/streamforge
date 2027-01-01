package integration

import (
	"net"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"github.com/pion/rtcp"
	"github.com/pion/webrtc/v4"
	"github.com/pion/webrtc/v4/pkg/media"

	"streamforge/internal/protocol"
)

func sendControl(t *testing.T, conn *websocket.Conn, m protocol.ControlMessage) {
	t.Helper()
	payload, err := protocol.EncodeControl(m)
	if err != nil {
		t.Fatal(err)
	}
	send(t, conn, protocol.PacketTypeControl, payload)
}

// receiveControl skips other control messages until one of the wanted type arrives.
func receiveControl(t *testing.T, conn *websocket.Conn, want protocol.ControlType) protocol.ControlMessage {
	t.Helper()
	for {
		message, err := protocol.DecodeControl(receive(t, conn, protocol.PacketTypeControl))
		if err != nil {
			t.Fatal(err)
		}
		if message.Type == want {
			return message
		}
	}
}

func newPeer(t *testing.T) *webrtc.PeerConnection {
	t.Helper()
	settings := webrtc.SettingEngine{}
	settings.SetIncludeLoopbackCandidate(true)
	settings.SetIPFilter(func(ip net.IP) bool { return !ip.IsLinkLocalUnicast() })
	media := &webrtc.MediaEngine{}
	if err := media.RegisterDefaultCodecs(); err != nil {
		t.Fatal(err)
	}
	pc, err := webrtc.NewAPI(webrtc.WithSettingEngine(settings), webrtc.WithMediaEngine(media)).NewPeerConnection(webrtc.Configuration{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = pc.Close() })
	return pc
}

// describe applies a local description and waits for its candidates.
func describe(t *testing.T, pc *webrtc.PeerConnection, sdp webrtc.SessionDescription, err error) string {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
	gathered := webrtc.GatheringCompletePromise(pc)
	if err := pc.SetLocalDescription(sdp); err != nil {
		t.Fatal(err)
	}
	<-gathered
	return pc.LocalDescription().SDP
}

// publish connects a fake agent that sends an H.264 picture every 20 ms.
func publish(t *testing.T, agent *websocket.Conn) {
	t.Helper()
	pc := newPeer(t)
	track, err := webrtc.NewTrackLocalStaticSample(webrtc.RTPCodecCapability{
		MimeType: webrtc.MimeTypeH264, ClockRate: 90000, SDPFmtpLine: "level-asymmetry-allowed=1;packetization-mode=1;profile-level-id=42e01f",
	}, "video", "screen")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := pc.AddTrack(track); err != nil {
		t.Fatal(err)
	}
	offer, err := pc.CreateOffer(nil)
	sendControl(t, agent, protocol.ControlMessage{Type: protocol.ControlRTCOffer, SDP: describe(t, pc, offer, err)})
	answer := receiveControl(t, agent, protocol.ControlRTCAnswer)
	if err := pc.SetRemoteDescription(webrtc.SessionDescription{Type: webrtc.SDPTypeAnswer, SDP: answer.SDP}); err != nil {
		t.Fatal(err)
	}
	stop := make(chan struct{})
	t.Cleanup(func() { close(stop) })
	go func() {
		for ticker := time.NewTicker(20 * time.Millisecond); ; {
			select {
			case <-stop:
				ticker.Stop()
				return
			case <-ticker.C:
				_ = track.WriteSample(media.Sample{Data: []byte{0, 0, 0, 1, 0x65, 1, 2, 3, 4}, Duration: 20 * time.Millisecond})
			}
		}
	}()
}

// watch answers the server's offer and returns once video arrives.
func watch(t *testing.T, viewer *websocket.Conn) (*webrtc.PeerConnection, *webrtc.TrackRemote) {
	t.Helper()
	offer := receiveControl(t, viewer, protocol.ControlRTCOffer)
	pc := newPeer(t)
	tracks := make(chan *webrtc.TrackRemote, 1)
	pc.OnTrack(func(track *webrtc.TrackRemote, _ *webrtc.RTPReceiver) { tracks <- track })
	if err := pc.SetRemoteDescription(webrtc.SessionDescription{Type: webrtc.SDPTypeOffer, SDP: offer.SDP}); err != nil {
		t.Fatal(err)
	}
	answer, err := pc.CreateAnswer(nil)
	sendControl(t, viewer, protocol.ControlMessage{Type: protocol.ControlRTCAnswer, SDP: describe(t, pc, answer, err)})
	select {
	case track := <-tracks:
		_ = track.SetReadDeadline(time.Now().Add(5 * time.Second))
		if packet, _, err := track.ReadRTP(); err != nil || len(packet.Payload) == 0 {
			t.Fatalf("read video: %v, %v", packet, err)
		}
		return pc, track
	case <-time.After(5 * time.Second):
		t.Fatal("no video track")
		return nil, nil
	}
}

func TestRTC_VideoReachesEarlyAndLateViewers(t *testing.T) {
	created, wsURL, agent := startControlSession(t)
	early, _ := joinViewer(t, wsURL, created.ViewerToken)
	publish(t, agent)
	watch(t, early)
	late, _ := joinViewer(t, wsURL, created.ViewerToken)
	watch(t, late)
}

func TestRTC_ViewerFeedbackReachesAgent(t *testing.T) {
	created, wsURL, agent := startControlSession(t)
	publish(t, agent)
	viewer, _ := joinViewer(t, wsURL, created.ViewerToken)
	pc, track := watch(t, viewer)
	receiveControl(t, agent, protocol.ControlKeyframe) // A new viewer needs one to start.

	time.Sleep(600 * time.Millisecond) // Requests closer together are merged.
	ssrc := uint32(track.SSRC())
	if err := pc.WriteRTCP([]rtcp.Packet{&rtcp.PictureLossIndication{MediaSSRC: ssrc}}); err != nil {
		t.Fatal(err)
	}
	receiveControl(t, agent, protocol.ControlKeyframe)
	if err := pc.WriteRTCP([]rtcp.Packet{&rtcp.ReceiverEstimatedMaximumBitrate{Bitrate: 2_000_000, SSRCs: []uint32{ssrc}}}); err != nil {
		t.Fatal(err)
	}
	if got := receiveControl(t, agent, protocol.ControlBitrate).BitsPerSecond; got < 1_900_000 || got > 2_000_000 {
		t.Fatalf("bitrate %d, want about 2000000", got)
	}
}

func TestRTC_AgentReconnectGivesViewersNewVideo(t *testing.T) {
	created, wsURL, agent := startControlSession(t)
	publish(t, agent)
	viewer, _ := joinViewer(t, wsURL, created.ViewerToken)
	watch(t, viewer)

	_ = agent.Close()
	time.Sleep(200 * time.Millisecond)
	again := dialWS(t, wsURL)
	defer again.Close()
	performHandshake(t, again, "agent", created.AgentToken)
	publish(t, again)
	watch(t, viewer)
}

func TestRTC_RejectsBadOffer(t *testing.T) {
	_, _, agent := startControlSession(t)
	sendControl(t, agent, protocol.ControlMessage{Type: protocol.ControlRTCOffer, SDP: "nonsense"})
	receive(t, agent, protocol.PacketTypeError)
}
