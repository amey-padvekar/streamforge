// Package rtc forwards an agent's H.264 video to viewers over WebRTC.
// Signalling travels in CONTROL messages on the session's WebSockets.
package rtc

import (
	"errors"
	"fmt"
	"log/slog"
	"net"
	"sync"
	"time"

	"github.com/pion/ice/v4"
	"github.com/pion/interceptor"
	"github.com/pion/rtcp"
	"github.com/pion/webrtc/v4"

	"streamforge/internal/protocol"
	"streamforge/internal/server/session"
)

const (
	keyframeInterval = 500 * time.Millisecond
	gatherTimeout    = 5 * time.Second
)

// codec is the one format agents may send. Browsers match on its profile.
var codec = webrtc.RTPCodecParameters{
	PayloadType: 102,
	RTPCodecCapability: webrtc.RTPCodecCapability{
		MimeType:    webrtc.MimeTypeH264,
		ClockRate:   90000,
		SDPFmtpLine: "level-asymmetry-allowed=1;packetization-mode=1;profile-level-id=42e01f",
		// Without transport-cc, browsers report their bandwidth as REMB, which is easy to pass on.
		RTCPFeedback: []webrtc.RTCPFeedback{{Type: "goog-remb"}, {Type: "nack"}, {Type: "nack", Parameter: "pli"}, {Type: "ccm", Parameter: "fir"}},
	},
}

// Config says how browsers and agents reach this server over UDP.
type Config struct {
	UDPPort  int    // All connections share it. 0 picks a random port for each.
	PublicIP string // Announced instead of this computer's own addresses.
	TURNPort int    // Helps the two sides of private sessions reach each other, over UDP and TCP. 0 is off.
}

// Hub holds the video of every session.
type Hub struct {
	api   *webrtc.API
	relay *relay // nil when it is off.

	mu    sync.Mutex
	rooms map[*session.Session]*room
}

type room struct {
	agent        *webrtc.PeerConnection
	video        *webrtc.TrackLocalStaticRTP // nil until the agent's video arrives.
	viewers      map[string]*viewer
	lastKeyframe time.Time
	sentBitrate  uint64
}

type viewer struct {
	pc      *webrtc.PeerConnection // nil while there is no video.
	bitrate uint64                 // 0 until the viewer reports one.
}

// NewHub returns a hub, or an error when the UDP port is taken.
func NewHub(config Config) (*Hub, error) {
	media := &webrtc.MediaEngine{}
	if err := media.RegisterCodec(codec, webrtc.RTPCodecTypeVideo); err != nil {
		return nil, err
	}
	interceptors := &interceptor.Registry{}
	if err := webrtc.ConfigureNack(media, interceptors); err != nil {
		return nil, err
	}
	if err := webrtc.ConfigureRTCPReports(interceptors); err != nil {
		return nil, err
	}

	settings := webrtc.SettingEngine{}
	settings.SetIncludeLoopbackCandidate(true) // Everything may run on one offline computer.
	settings.SetIPFilter(usableIP)
	if config.PublicIP != "" {
		settings.SetNAT1To1IPs([]string{config.PublicIP}, webrtc.ICECandidateTypeHost)
	}
	if config.UDPPort != 0 {
		mux, err := ice.NewMultiUDPMuxFromPort(config.UDPPort, ice.UDPMuxFromPortWithLoopback(), ice.UDPMuxFromPortWithIPFilter(usableIP))
		if err != nil {
			return nil, fmt.Errorf("listen on UDP port %d: %w", config.UDPPort, err)
		}
		settings.SetICEUDPMux(mux)
	}
	var helper *relay
	if config.TURNPort != 0 {
		var err error
		if helper, err = newRelay(fmt.Sprintf(":%d", config.TURNPort)); err != nil {
			return nil, fmt.Errorf("listen on TURN port %d: %w", config.TURNPort, err)
		}
	}
	return &Hub{
		api:   webrtc.NewAPI(webrtc.WithMediaEngine(media), webrtc.WithInterceptorRegistry(interceptors), webrtc.WithSettingEngine(settings)),
		relay: helper,
		rooms: make(map[*session.Session]*room),
	}, nil
}

// AgentOffer accepts the agent's video and sends it the answer.
func (h *Hub) AgentOffer(s *session.Session, sdp string) error {
	pc, err := h.api.NewPeerConnection(webrtc.Configuration{})
	if err != nil {
		return err
	}
	pc.OnTrack(func(remote *webrtc.TrackRemote, _ *webrtc.RTPReceiver) { h.forward(s, pc, remote) })
	err = pc.SetRemoteDescription(webrtc.SessionDescription{Type: webrtc.SDPTypeOffer, SDP: sdp})
	if err != nil {
		_ = pc.Close()
		return err
	}
	answer, err := pc.CreateAnswer(nil)
	if err == nil {
		err = setLocal(pc, answer)
	}
	if err != nil {
		_ = pc.Close()
		return err
	}

	h.mu.Lock()
	r := h.room(s)
	old := r.agent
	r.agent, r.video, r.sentBitrate = pc, nil, 0
	h.mu.Unlock()
	if old != nil {
		_ = old.Close()
	}
	toAgent(s, protocol.ControlMessage{Type: protocol.ControlRTCAnswer, SDP: pc.LocalDescription().SDP})
	return nil
}

// AgentLeft ends the session's video.
func (h *Hub) AgentLeft(s *session.Session) {
	h.mu.Lock()
	defer h.mu.Unlock()
	r, ok := h.rooms[s]
	if !ok || r.agent == nil {
		return
	}
	closeLater(r.agent)
	r.agent, r.video = nil, nil
	for _, v := range r.viewers {
		closeLater(v.pc)
		v.pc, v.bitrate = nil, 0
	}
	h.removeIfEmpty(s, r)
}

// ViewerJoined offers the viewer the session's video, now or when it starts.
func (h *Hub) ViewerJoined(s *session.Session, viewerID string) {
	if s.Private {
		if h.relay != nil {
			h.relay.admit(viewerID)
		}
		h.introduce(s, viewerID)
		return
	}
	h.mu.Lock()
	r := h.room(s)
	r.viewers[viewerID] = &viewer{}
	started := r.video != nil
	h.mu.Unlock()
	if started {
		h.offer(s, viewerID)
	}
}

// ViewerLeft closes the viewer's connection.
func (h *Hub) ViewerLeft(s *session.Session, viewerID string) {
	if s.Private {
		if h.relay != nil {
			h.relay.dismiss(viewerID)
		}
		toAgent(s, protocol.ControlMessage{Type: protocol.ControlViewerLeft, ViewerID: viewerID})
		return
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	r, ok := h.rooms[s]
	if !ok || r.viewers[viewerID] == nil {
		return
	}
	closeLater(r.viewers[viewerID].pc)
	delete(r.viewers, viewerID)
	h.sendBitrate(s, r)
	h.removeIfEmpty(s, r)
}

// ViewerAnswer completes the connection that offer started.
func (h *Hub) ViewerAnswer(s *session.Session, viewerID string, answer protocol.ControlMessage) error {
	if s.Private {
		toAgent(s, protocol.ControlMessage{Type: protocol.ControlRTCAnswer, ViewerID: viewerID, SDP: answer.SDP, Proofs: answer.Proofs})
		return nil
	}
	h.mu.Lock()
	var pc *webrtc.PeerConnection
	if r, ok := h.rooms[s]; ok && r.viewers[viewerID] != nil {
		pc = r.viewers[viewerID].pc
	}
	h.mu.Unlock()
	if pc == nil {
		return nil // The agent left while the viewer was answering.
	}
	if pc.SignalingState() != webrtc.SignalingStateHaveLocalOffer {
		return errors.New("no offer is waiting for an answer")
	}
	return pc.SetRemoteDescription(webrtc.SessionDescription{Type: webrtc.SDPTypeAnswer, SDP: answer.SDP})
}

// forward copies the agent's packets to all viewers until the agent stops.
func (h *Hub) forward(s *session.Session, agent *webrtc.PeerConnection, remote *webrtc.TrackRemote) {
	video, err := webrtc.NewTrackLocalStaticRTP(codec.RTPCodecCapability, "video", "screen")
	if err != nil {
		slog.Error("creating video track failed", "sessionId", s.ID, "errorCategory", "internal", "error", err)
		return
	}
	h.mu.Lock()
	r, ok := h.rooms[s]
	if !ok || r.agent != agent {
		h.mu.Unlock()
		return
	}
	r.video = video
	ids := make([]string, 0, len(r.viewers))
	for id := range r.viewers {
		ids = append(ids, id)
	}
	h.mu.Unlock()
	slog.Info("video started", "sessionId", s.ID, "role", session.RoleAgent)
	for _, id := range ids {
		go h.offer(s, id)
	}

	for {
		packet, _, err := remote.ReadRTP()
		if err != nil {
			slog.Info("video ended", "sessionId", s.ID, "role", session.RoleAgent, "reason", err.Error())
			return
		}
		if packet.Marker { // The last packet of a picture.
			s.AddReceivedFrames(1)
		}
		// Extension IDs were agreed with the agent, not with the viewers.
		packet.Extension, packet.Extensions = false, nil
		_ = video.WriteRTP(packet) // A failing viewer is handled by its own connection state.
	}
}

// offer gives a viewer a new connection to the current video.
func (h *Hub) offer(s *session.Session, viewerID string) {
	pc, err := h.newViewerConnection(s, viewerID)
	if err != nil {
		slog.Warn("offering video failed", "sessionId", s.ID, "viewerId", viewerID, "errorCategory", "internal", "error", err)
		return
	}
	if pc != nil {
		toViewer(s, viewerID, protocol.ControlMessage{Type: protocol.ControlRTCOffer, SDP: pc.LocalDescription().SDP})
	}
}

func (h *Hub) newViewerConnection(s *session.Session, viewerID string) (*webrtc.PeerConnection, error) {
	h.mu.Lock()
	var video *webrtc.TrackLocalStaticRTP
	if r, ok := h.rooms[s]; ok {
		video = r.video
	}
	h.mu.Unlock()
	if video == nil {
		return nil, nil
	}

	pc, err := h.api.NewPeerConnection(webrtc.Configuration{})
	if err != nil {
		return nil, err
	}
	sender, err := pc.AddTrack(video)
	if err != nil {
		_ = pc.Close()
		return nil, err
	}
	pc.OnConnectionStateChange(func(state webrtc.PeerConnectionState) {
		switch state {
		case webrtc.PeerConnectionStateConnected:
			h.requestKeyframe(s)
		case webrtc.PeerConnectionStateFailed:
			if h.current(s, viewerID, pc) {
				slog.Warn("viewer video connection failed; offering again", "sessionId", s.ID, "viewerId", viewerID, "errorCategory", "transport")
				go h.offer(s, viewerID)
			}
		}
	})
	offer, err := pc.CreateOffer(nil)
	if err == nil {
		err = setLocal(pc, offer)
	}
	if err != nil {
		_ = pc.Close()
		return nil, err
	}

	h.mu.Lock()
	r, ok := h.rooms[s]
	if !ok || r.video != video || r.viewers[viewerID] == nil {
		h.mu.Unlock()
		_ = pc.Close() // The viewer or this video is gone.
		return nil, nil
	}
	v := r.viewers[viewerID]
	closeLater(v.pc)
	v.pc, v.bitrate = pc, 0
	h.mu.Unlock()

	go h.readFeedback(s, viewerID, pc, sender)
	return pc, nil
}

// readFeedback passes a viewer's requests on to the agent until the connection closes.
func (h *Hub) readFeedback(s *session.Session, viewerID string, pc *webrtc.PeerConnection, sender *webrtc.RTPSender) {
	for {
		packets, _, err := sender.ReadRTCP()
		if err != nil {
			return
		}
		for _, packet := range packets {
			switch p := packet.(type) {
			case *rtcp.PictureLossIndication, *rtcp.FullIntraRequest:
				h.requestKeyframe(s)
			case *rtcp.ReceiverEstimatedMaximumBitrate:
				h.mu.Lock()
				if r, ok := h.rooms[s]; ok && r.viewers[viewerID] != nil && r.viewers[viewerID].pc == pc {
					r.viewers[viewerID].bitrate = uint64(p.Bitrate)
					h.sendBitrate(s, r)
				}
				h.mu.Unlock()
			}
		}
	}
}

// requestKeyframe asks the agent for a key frame, at most once per keyframeInterval.
func (h *Hub) requestKeyframe(s *session.Session) {
	h.mu.Lock()
	r, ok := h.rooms[s]
	wait := time.Duration(0)
	if ok {
		wait = keyframeInterval - time.Since(r.lastKeyframe)
		if wait <= 0 {
			r.lastKeyframe = time.Now()
		}
	}
	h.mu.Unlock()
	// A request that comes too early is dropped: viewers repeat theirs until they can draw.
	if ok && wait <= 0 {
		toAgent(s, protocol.ControlMessage{Type: protocol.ControlKeyframe})
	}
}

// sendBitrate tells the agent what the slowest viewer can receive, when that changed by over 5%.
func (h *Hub) sendBitrate(s *session.Session, r *room) {
	lowest := uint64(0)
	for _, v := range r.viewers {
		if v.bitrate > 0 && (lowest == 0 || v.bitrate < lowest) {
			lowest = v.bitrate
		}
	}
	change := max(lowest, r.sentBitrate) - min(lowest, r.sentBitrate)
	if lowest == 0 || r.agent == nil || change*20 <= r.sentBitrate {
		return
	}
	r.sentBitrate = lowest
	toAgent(s, protocol.ControlMessage{Type: protocol.ControlBitrate, BitsPerSecond: lowest})
}

func (h *Hub) current(s *session.Session, viewerID string, pc *webrtc.PeerConnection) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	r, ok := h.rooms[s]
	return ok && r.viewers[viewerID] != nil && r.viewers[viewerID].pc == pc
}

func (h *Hub) room(s *session.Session) *room {
	r, ok := h.rooms[s]
	if !ok {
		r = &room{viewers: make(map[string]*viewer)}
		h.rooms[s] = r
	}
	return r
}

func (h *Hub) removeIfEmpty(s *session.Session, r *room) {
	if r.agent == nil && len(r.viewers) == 0 {
		delete(h.rooms, s)
	}
}

// usableIP leaves out link-local addresses. Each VPN and virtual interface has one,
// they rarely connect, and trying them all delays the ones that do.
func usableIP(ip net.IP) bool { return !ip.IsLinkLocalUnicast() }

// setLocal applies a description and waits until it lists every address.
func setLocal(pc *webrtc.PeerConnection, sdp webrtc.SessionDescription) error {
	gathered := webrtc.GatheringCompletePromise(pc)
	if err := pc.SetLocalDescription(sdp); err != nil {
		return err
	}
	select {
	case <-gathered:
		return nil
	case <-time.After(gatherTimeout):
		return errors.New("finding network addresses timed out")
	}
}

// closeLater closes outside the hub lock, because closing waits for callbacks that take it.
func closeLater(pc *webrtc.PeerConnection) {
	if pc != nil {
		go func() { _ = pc.Close() }()
	}
}

func toAgent(s *session.Session, m protocol.ControlMessage) {
	packet, err := protocol.BuildControlPacket(m)
	if err != nil {
		slog.Error("building control packet failed", "sessionId", s.ID, "errorCategory", "internal", "error", err)
		return
	}
	if _, dropped := s.EnqueueInputForAgent(packet); dropped {
		slog.Warn("control message dropped", "sessionId", s.ID, "role", session.RoleAgent, "type", m.Type, "errorCategory", "backpressure")
	}
}

func toViewer(s *session.Session, viewerID string, m protocol.ControlMessage) {
	packet, err := protocol.BuildControlPacket(m)
	if err != nil {
		slog.Error("building control packet failed", "sessionId", s.ID, "errorCategory", "internal", "error", err)
		return
	}
	if !s.SendToViewer(viewerID, packet) {
		slog.Warn("control message dropped", "sessionId", s.ID, "viewerId", viewerID, "type", m.Type, "errorCategory", "backpressure")
	}
}
