package app

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"net"
	"net/http"
	"time"

	"github.com/pion/turn/v5"
)

type TurnService struct {
	server       *turn.Server
	publicIP     string
	port         int
	sharedSecret string
}

type iceServerConfig struct {
	URLs       []string `json:"urls"`
	Username   string   `json:"username,omitempty"`
	Credential string   `json:"credential,omitempty"`
}

func NewTurnService(cfg Config) (*TurnService, error) {
	if cfg.PublicIP == "" {
		return nil, nil
	}
	if net.ParseIP(cfg.PublicIP) == nil {
		return nil, fmt.Errorf("PUBLIC_IP is invalid: %s", cfg.PublicIP)
	}
	if cfg.TurnMin <= 0 || cfg.TurnMax < cfg.TurnMin {
		return nil, fmt.Errorf("invalid TURN relay port range")
	}
	if cfg.TurnPort <= 0 || cfg.TurnPort > 65535 || cfg.TurnMin > 65535 || cfg.TurnMax > 65535 {
		return nil, fmt.Errorf("TURN ports must be between 1 and 65535")
	}
	var secretBytes [32]byte
	if _, err := rand.Read(secretBytes[:]); err != nil {
		return nil, err
	}
	sharedSecret := hex.EncodeToString(secretBytes[:])

	udpConn, err := net.ListenPacket("udp4", fmt.Sprintf("0.0.0.0:%d", cfg.TurnPort))
	if err != nil {
		return nil, fmt.Errorf("listen TURN UDP: %w", err)
	}
	tcpListener, err := net.Listen("tcp4", fmt.Sprintf("0.0.0.0:%d", cfg.TurnPort))
	if err != nil {
		udpConn.Close()
		return nil, fmt.Errorf("listen TURN TCP: %w", err)
	}
	relayGenerator := &turn.RelayAddressGeneratorPortRange{
		RelayAddress: net.ParseIP(cfg.PublicIP),
		Address:      "0.0.0.0",
		MinPort:      uint16(cfg.TurnMin),
		MaxPort:      uint16(cfg.TurnMax),
		MaxRetries:   64,
	}
	server, err := turn.NewServer(turn.ServerConfig{
		Realm:       "filedrop",
		AuthHandler: turn.NewLongTermAuthHandler(sharedSecret, nil),
		PacketConnConfigs: []turn.PacketConnConfig{{
			PacketConn:            udpConn,
			RelayAddressGenerator: relayGenerator,
		}},
		ListenerConfigs: []turn.ListenerConfig{{
			Listener:              tcpListener,
			RelayAddressGenerator: relayGenerator,
		}},
	})
	if err != nil {
		udpConn.Close()
		tcpListener.Close()
		return nil, fmt.Errorf("start TURN server: %w", err)
	}
	return &TurnService{
		server:       server,
		publicIP:     cfg.PublicIP,
		port:         cfg.TurnPort,
		sharedSecret: sharedSecret,
	}, nil
}

func (t *TurnService) Close() {
	if t != nil && t.server != nil {
		_ = t.server.Close()
	}
}

func (t *TurnService) IceServers(roomID string) ([]iceServerConfig, error) {
	servers := []iceServerConfig{{
		URLs: []string{
			fmt.Sprintf("stun:%s:%d", t.publicIP, t.port),
			fmt.Sprintf("turn:%s:%d?transport=udp", t.publicIP, t.port),
			fmt.Sprintf("turn:%s:%d?transport=tcp", t.publicIP, t.port),
		},
	}}
	username, credential, err := turn.GenerateLongTermTURNRESTCredentials(
		t.sharedSecret, roomID, 2*time.Hour)
	if err != nil {
		return nil, err
	}
	servers[0].Username = username
	servers[0].Credential = credential
	return servers, nil
}

func (s *Server) handleICE(w http.ResponseWriter, r *http.Request) {
	roomID := r.URL.Query().Get("room")
	if len(roomID) < 16 || len(roomID) > 128 {
		writeError(w, http.StatusBadRequest, "房间号无效")
		return
	}
	servers, err := s.iceServers(roomID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "生成 TURN 凭据失败")
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, map[string]any{"iceServers": servers})
}

func (s *Server) iceServers(roomID string) ([]iceServerConfig, error) {
	if s.turn != nil {
		return s.turn.IceServers(roomID)
	}
	servers := make([]iceServerConfig, 0, len(s.cfg.STUNURLs))
	if len(s.cfg.STUNURLs) > 0 {
		servers = append(servers, iceServerConfig{URLs: s.cfg.STUNURLs})
	}
	return servers, nil
}
