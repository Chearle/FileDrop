package app

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"sort"
	"sync"
	"time"
)

type signalOffer struct {
	ID  string `json:"id"`
	SDP string `json:"sdp"`
}

type signalRoom struct {
	lastHost  time.Time
	hostSince time.Time
	hostName  string
	offers    []signalOffer
	answers   map[string]string
	notify    chan struct{}
}

type SignalingServer struct {
	mu    sync.Mutex
	rooms map[string]*signalRoom
}

func NewSignalingServer() *SignalingServer {
	server := &SignalingServer{rooms: make(map[string]*signalRoom)}
	go server.cleanup()
	return server
}

func (s *SignalingServer) cleanup() {
	ticker := time.NewTicker(2 * time.Minute)
	defer ticker.Stop()
	for now := range ticker.C {
		s.mu.Lock()
		for roomID, room := range s.rooms {
			if now.Sub(room.lastHost) > 15*time.Minute {
				delete(s.rooms, roomID)
			}
		}
		s.mu.Unlock()
	}
}

func (s *SignalingServer) roomLocked(id string) *signalRoom {
	room := s.rooms[id]
	if room == nil {
		room = &signalRoom{
			answers: make(map[string]string),
			notify:  make(chan struct{}),
		}
		s.rooms[id] = room
	}
	return room
}

func notify(room *signalRoom) {
	close(room.notify)
	room.notify = make(chan struct{})
}

func (s *SignalingServer) hostOnline(roomID string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	room := s.rooms[roomID]
	return room != nil && time.Since(room.lastHost) < 45*time.Second
}

func (s *SignalingServer) waitOffers(ctx context.Context, roomID, hostName string, timeout time.Duration) []signalOffer {
	deadline := time.NewTimer(timeout)
	defer deadline.Stop()
	for {
		s.mu.Lock()
		room := s.roomLocked(roomID)
		room.lastHost = time.Now()
		if room.hostSince.IsZero() {
			room.hostSince = room.lastHost
		}
		if hostName != "" {
			room.hostName = hostName
		}
		if len(room.offers) > 0 {
			offers := room.offers
			room.offers = nil
			s.mu.Unlock()
			return offers
		}
		changed := room.notify
		s.mu.Unlock()

		select {
		case <-ctx.Done():
			return nil
		case <-deadline.C:
			return nil
		case <-changed:
		}
	}
}

type onlineHost struct {
	RoomID   string    `json:"roomId"`
	Name     string    `json:"name"`
	OnlineAt time.Time `json:"onlineAt"`
}

func (s *SignalingServer) onlineHosts() []onlineHost {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := time.Now()
	hosts := make([]onlineHost, 0)
	for roomID, room := range s.rooms {
		if now.Sub(room.lastHost) > 45*time.Second {
			continue
		}
		name := room.hostName
		if name == "" {
			name = "FileDrop 主机"
		}
		hosts = append(hosts, onlineHost{RoomID: roomID, Name: name, OnlineAt: room.hostSince})
	}
	sort.Slice(hosts, func(i, j int) bool {
		return hosts[i].OnlineAt.Before(hosts[j].OnlineAt)
	})
	return hosts
}

func (s *SignalingServer) addOffer(roomID string, offer signalOffer) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	room := s.roomLocked(roomID)
	if time.Since(room.lastHost) > 45*time.Second {
		return false
	}
	room.offers = append(room.offers, offer)
	notify(room)
	return true
}

func (s *SignalingServer) setAnswer(roomID, clientID, answer string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	room := s.roomLocked(roomID)
	room.answers[clientID] = answer
	notify(room)
}

func (s *SignalingServer) waitAnswer(ctx context.Context, roomID, clientID string, timeout time.Duration) (string, bool) {
	deadline := time.NewTimer(timeout)
	defer deadline.Stop()
	for {
		s.mu.Lock()
		room := s.roomLocked(roomID)
		if answer, ok := room.answers[clientID]; ok {
			delete(room.answers, clientID)
			s.mu.Unlock()
			return answer, true
		}
		changed := room.notify
		s.mu.Unlock()

		select {
		case <-ctx.Done():
			return "", false
		case <-deadline.C:
			return "", false
		case <-changed:
		}
	}
}

func (s *Server) handleSignalHost(w http.ResponseWriter, r *http.Request) {
	roomID := r.URL.Query().Get("room")
	if len(roomID) < 16 || len(roomID) > 128 {
		writeError(w, http.StatusBadRequest, "房间号无效")
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	offers := s.signaling.waitOffers(r.Context(), roomID, r.URL.Query().Get("name"), 25*time.Second)
	writeJSON(w, http.StatusOK, map[string]any{"offers": offers})
}

func (s *Server) handleHostList(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, map[string]any{"hosts": s.signaling.onlineHosts()})
}

func (s *Server) handleSignalOffer(w http.ResponseWriter, r *http.Request) {
	var req signalOffer
	if err := decodeSignalJSON(r, &req); err != nil || req.ID == "" || req.SDP == "" {
		writeError(w, http.StatusBadRequest, "WebRTC Offer 无效")
		return
	}
	roomID := r.URL.Query().Get("room")
	if !s.signaling.addOffer(roomID, req) {
		writeError(w, http.StatusServiceUnavailable, "主机尚未连接信令服务器")
		return
	}
	writeJSON(w, http.StatusAccepted, map[string]string{"status": "queued"})
}

func (s *Server) handleSignalAnswerPost(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ClientID string `json:"clientId"`
		SDP      string `json:"sdp"`
	}
	if err := decodeSignalJSON(r, &req); err != nil || req.ClientID == "" || req.SDP == "" {
		writeError(w, http.StatusBadRequest, "WebRTC Answer 无效")
		return
	}
	s.signaling.setAnswer(r.URL.Query().Get("room"), req.ClientID, req.SDP)
	writeJSON(w, http.StatusAccepted, map[string]string{"status": "delivered"})
}

func (s *Server) handleSignalAnswerGet(w http.ResponseWriter, r *http.Request) {
	clientID := r.URL.Query().Get("client")
	if clientID == "" {
		writeError(w, http.StatusBadRequest, "缺少客户端编号")
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	answer, ok := s.signaling.waitAnswer(r.Context(), r.URL.Query().Get("room"), clientID, 25*time.Second)
	if !ok {
		writeError(w, http.StatusGatewayTimeout, "等待主机应答超时")
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"sdp": answer})
}

func (s *Server) handleSignalStatus(w http.ResponseWriter, r *http.Request) {
	roomID := r.URL.Query().Get("room")
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, map[string]bool{"hostOnline": s.signaling.hostOnline(roomID)})
}

func decodeSignalJSON(r *http.Request, destination any) error {
	defer r.Body.Close()
	decoder := json.NewDecoder(io.LimitReader(r.Body, 2<<20))
	return decoder.Decode(destination)
}
