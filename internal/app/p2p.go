package app

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/pion/webrtc/v4"
	"golang.org/x/crypto/pbkdf2"
)

const (
	p2pChunkSize    = int64(1 << 20)
	p2pWirePartSize = 128 << 10
)

type PeerStatus struct {
	Active      bool   `json:"active"`
	Connected   bool   `json:"connected"`
	Connecting  bool   `json:"connecting"`
	RoomID      string `json:"roomId,omitempty"`
	JoinURL     string `json:"joinUrl,omitempty"`
	SignalURL   string `json:"signalUrl,omitempty"`
	Connections int    `json:"connections"`
	Error       string `json:"error,omitempty"`
}

type PeerAgent struct {
	app            *Server
	signalURL      string
	roomID         string
	joinURL        string
	ctx            context.Context
	cancel         context.CancelFunc
	client         *http.Client
	signalPassword string
	hostToken      string

	mu                  sync.Mutex
	signalAuthMu        sync.Mutex
	signalAuthenticated bool
	status              PeerStatus
	connections         map[*peerConnectionState]struct{}
	iceMu               sync.Mutex
	iceServers          []webrtc.ICEServer
	iceExpires          time.Time
}

func NewPeerAgent(app *Server) *PeerAgent {
	ctx, cancel := context.WithCancel(context.Background())
	jar, _ := cookiejar.New(nil)
	return &PeerAgent{
		app:            app,
		signalURL:      app.cfg.SignalURL,
		roomID:         app.cfg.RoomID,
		signalPassword: app.cfg.SignalPassword,
		hostToken:      app.cfg.HostToken,
		ctx:            ctx,
		cancel:         cancel,
		client:         &http.Client{Timeout: 40 * time.Second, Jar: jar},
		connections:    make(map[*peerConnectionState]struct{}),
	}
}

func (a *PeerAgent) Start() error {
	status := PeerStatus{SignalURL: a.signalURL, Active: true}
	if a.signalURL == "" {
		status.Error = "未配置 SIGNAL_URL"
		a.setStatus(status)
		return errors.New(status.Error)
	}
	parsed, err := url.Parse(a.signalURL)
	if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Host == "" {
		status.Error = "SIGNAL_URL 必须是有效的 http(s) 地址"
		a.setStatus(status)
		return errors.New(status.Error)
	}
	if a.roomID == "" {
		a.roomID, err = loadOrCreateRoom(a.app.runtime)
		if err != nil {
			status.Error = "无法创建房间号"
			a.setStatus(status)
			return err
		}
	}
	if len(a.roomID) < 16 || len(a.roomID) > 128 {
		status.Error = "房间号长度必须为 16 到 128 个字符"
		a.setStatus(status)
		return errors.New(status.Error)
	}
	status.RoomID = a.roomID
	a.joinURL = a.signalURL + "/"
	status.JoinURL = a.joinURL
	a.setStatus(status)
	_ = a.iceConfig()
	go a.run()
	return nil
}

func (a *PeerAgent) Close() {
	a.cancel()
	a.mu.Lock()
	connections := make([]*peerConnectionState, 0, len(a.connections))
	for state := range a.connections {
		connections = append(connections, state)
	}
	a.mu.Unlock()
	for _, state := range connections {
		_ = state.pc.Close()
	}
}

func (a *PeerAgent) JoinURL() string {
	return a.joinURL
}

func (a *PeerAgent) Status() PeerStatus {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.status
}

func (a *PeerAgent) setStatus(status PeerStatus) {
	a.mu.Lock()
	status.RoomID = a.roomID
	status.JoinURL = a.joinURL
	status.SignalURL = a.signalURL
	status.Active = true
	status.Connections = len(a.connections)
	a.status = status
	a.mu.Unlock()
}

func (a *PeerAgent) setError(err error) {
	a.iceMu.Lock()
	a.iceExpires = time.Time{}
	a.iceMu.Unlock()
	status := a.Status()
	status.Connecting = false
	status.Error = ""
	if err != nil {
		status.Error = err.Error()
	}
	a.setStatus(status)
}

func (a *PeerAgent) run() {
	backoff := time.Second
	for {
		if a.ctx.Err() != nil {
			return
		}
		if err := a.ensureSignalLogin(false); err != nil {
			a.setError(err)
			select {
			case <-a.ctx.Done():
				return
			case <-time.After(backoff):
			}
			if backoff < 15*time.Second {
				backoff *= 2
			}
			continue
		}
		offers, err := a.pollOffers()
		if err != nil {
			if a.ctx.Err() != nil {
				return
			}
			a.setError(err)
			select {
			case <-a.ctx.Done():
				return
			case <-time.After(backoff):
			}
			if backoff < 15*time.Second {
				backoff *= 2
			}
			continue
		}
		backoff = time.Second
		status := a.Status()
		status.Connected = true
		status.Connecting = false
		status.Error = ""
		a.setStatus(status)
		for _, offer := range offers {
			go a.acceptOffer(offer)
		}
	}
}

func (a *PeerAgent) pollOffers() ([]signalOffer, error) {
	endpoint := a.signalURL + "/api/signaling/host?room=" + url.QueryEscape(a.roomID) +
		"&name=" + url.QueryEscape(a.hostName())
	req, err := http.NewRequestWithContext(a.ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, err
	}
	a.authorizeHostRequest(req)
	resp, err := a.client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("连接信令服务器失败: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		if resp.StatusCode == http.StatusUnauthorized {
			a.invalidateSignalLogin()
		}
		return nil, fmt.Errorf("信令服务器返回 %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}
	var payload struct {
		Offers []signalOffer `json:"offers"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&payload); err != nil {
		return nil, err
	}
	return payload.Offers, nil
}

func (a *PeerAgent) hostName() string {
	if a.app.cfg.HostName != "" {
		return a.app.cfg.HostName
	}
	name, err := os.Hostname()
	if err != nil || name == "" {
		return "FileDrop 主机"
	}
	return name
}

func (a *PeerAgent) ensureSignalLogin(force bool) error {
	a.signalAuthMu.Lock()
	defer a.signalAuthMu.Unlock()
	if a.signalAuthenticated && !force {
		return nil
	}
	if a.hostToken != "" {
		a.signalAuthenticated = true
		return nil
	}
	if a.signalPassword == "" {
		a.signalAuthenticated = true
		return nil
	}
	raw, _ := json.Marshal(map[string]string{"password": a.signalPassword})
	request, err := http.NewRequestWithContext(a.ctx, http.MethodPost,
		a.signalURL+"/api/login", bytes.NewReader(raw))
	if err != nil {
		return err
	}
	request.Header.Set("Content-Type", "application/json")
	response, err := a.client.Do(request)
	if err != nil {
		return fmt.Errorf("登录信令服务器失败：%w", err)
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(io.LimitReader(response.Body, 4096))
		return fmt.Errorf("信令服务器密码验证失败：%s", strings.TrimSpace(string(body)))
	}
	a.signalAuthenticated = true
	return nil
}

func (a *PeerAgent) invalidateSignalLogin() {
	a.signalAuthMu.Lock()
	a.signalAuthenticated = false
	a.signalAuthMu.Unlock()
}

func (a *PeerAgent) acceptOffer(offer signalOffer) {
	iceServers := a.iceConfig()
	pc, err := webrtc.NewPeerConnection(webrtc.Configuration{ICEServers: iceServers})
	if err != nil {
		log.Printf("create peer connection: %v", err)
		return
	}
	state := &peerConnectionState{
		agent:       a,
		pc:          pc,
		uploadLanes: make(map[string]*uploadLane),
	}
	a.mu.Lock()
	a.connections[state] = struct{}{}
	a.mu.Unlock()

	pc.OnDataChannel(state.attachDataChannel)
	pc.OnConnectionStateChange(func(connectionState webrtc.PeerConnectionState) {
		log.Printf("P2P 连接 %s 状态：%s", offer.ID, peerStateText(connectionState))
		status := a.Status()
		status.Connecting = connectionState == webrtc.PeerConnectionStateConnecting
		status.Connecting = status.Connecting || connectionState == webrtc.PeerConnectionStateNew
		if connectionState == webrtc.PeerConnectionStateFailed {
			status.Error = "P2P NAT 直连失败"
		}
		a.setStatus(status)
		if connectionState == webrtc.PeerConnectionStateFailed ||
			connectionState == webrtc.PeerConnectionStateClosed {
			a.removeConnection(state)
		}
	})

	status := a.Status()
	status.Connecting = true
	a.setStatus(status)

	if err := pc.SetRemoteDescription(webrtc.SessionDescription{
		Type: webrtc.SDPTypeOffer,
		SDP:  offer.SDP,
	}); err != nil {
		log.Printf("set remote description: %v", err)
		a.removeConnection(state)
		return
	}
	answer, err := pc.CreateAnswer(nil)
	if err != nil {
		log.Printf("create answer: %v", err)
		a.removeConnection(state)
		return
	}
	gatheringComplete := webrtc.GatheringCompletePromise(pc)
	if err := pc.SetLocalDescription(answer); err != nil {
		log.Printf("set local description: %v", err)
		a.removeConnection(state)
		return
	}
	select {
	case <-gatheringComplete:
	case <-time.After(8 * time.Second):
	case <-a.ctx.Done():
		a.removeConnection(state)
		return
	}
	if local := pc.LocalDescription(); local != nil {
		if err := a.postAnswer(offer.ID, local.SDP); err != nil {
			log.Printf("post answer: %v", err)
			a.removeConnection(state)
		}
	}
}

func peerStateText(state webrtc.PeerConnectionState) string {
	switch state {
	case webrtc.PeerConnectionStateNew:
		return "正在创建"
	case webrtc.PeerConnectionStateConnecting:
		return "正在连接"
	case webrtc.PeerConnectionStateConnected:
		return "已连接"
	case webrtc.PeerConnectionStateDisconnected:
		return "连接中断"
	case webrtc.PeerConnectionStateFailed:
		return "连接失败"
	case webrtc.PeerConnectionStateClosed:
		return "已关闭"
	default:
		return fmt.Sprintf("%v", state)
	}
}

func (a *PeerAgent) iceConfig() []webrtc.ICEServer {
	a.iceMu.Lock()
	defer a.iceMu.Unlock()
	if time.Now().Before(a.iceExpires) {
		return a.iceServers
	}
	if err := a.ensureSignalLogin(false); err != nil {
		if len(a.app.cfg.STUNURLs) > 0 {
			return []webrtc.ICEServer{{URLs: a.app.cfg.STUNURLs}}
		}
		return nil
	}
	endpoint := a.signalURL + "/api/ice?room=" + url.QueryEscape(a.roomID)
	req, err := http.NewRequestWithContext(a.ctx, http.MethodGet, endpoint, nil)
	if err == nil {
		a.authorizeHostRequest(req)
		resp, requestErr := a.client.Do(req)
		if requestErr == nil {
			defer resp.Body.Close()
			if resp.StatusCode == http.StatusOK {
				var payload struct {
					ICEServers []iceServerConfig `json:"iceServers"`
				}
				if json.NewDecoder(resp.Body).Decode(&payload) == nil {
					servers := make([]webrtc.ICEServer, 0, len(payload.ICEServers))
					for _, server := range payload.ICEServers {
						servers = append(servers, webrtc.ICEServer{
							URLs:       server.URLs,
							Username:   server.Username,
							Credential: server.Credential,
						})
					}
					a.iceServers = servers
					a.iceExpires = time.Now().Add(30 * time.Minute)
					return servers
				}
			}
			if resp.StatusCode == http.StatusUnauthorized {
				a.invalidateSignalLogin()
			}
		}
	}
	if len(a.app.cfg.STUNURLs) > 0 {
		return []webrtc.ICEServer{{URLs: a.app.cfg.STUNURLs}}
	}
	return nil
}

func (a *PeerAgent) postAnswer(clientID, sdp string) error {
	payload, _ := json.Marshal(map[string]string{"clientId": clientID, "sdp": sdp})
	endpoint := a.signalURL + "/api/signaling/answer?room=" + url.QueryEscape(a.roomID)
	req, err := http.NewRequestWithContext(a.ctx, http.MethodPost, endpoint, bytes.NewReader(payload))
	if err != nil {
		return err
	}
	a.authorizeHostRequest(req)
	req.Header.Set("Content-Type", "application/json")
	resp, err := a.client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusAccepted {
		if resp.StatusCode == http.StatusUnauthorized {
			a.invalidateSignalLogin()
		}
		return fmt.Errorf("answer rejected with status %d", resp.StatusCode)
	}
	return nil
}

func (a *PeerAgent) authorizeHostRequest(request *http.Request) {
	if a.hostToken != "" {
		request.Header.Set(hostTokenHeader, a.hostToken)
	}
}

func (a *PeerAgent) removeConnection(state *peerConnectionState) {
	a.mu.Lock()
	delete(a.connections, state)
	a.mu.Unlock()
	status := a.Status()
	status.Connections = len(a.connections)
	status.Connecting = false
	a.setStatus(status)
}

type peerConnectionState struct {
	agent          *PeerAgent
	pc             *webrtc.PeerConnection
	mu             sync.RWMutex
	sendMu         sync.Mutex
	control        *webrtc.DataChannel
	upload         *UploadSession
	uploadLanes    map[string]*uploadLane
	downloadDC     *webrtc.DataChannel
	downloadMu     sync.Mutex
	downloadCancel atomic.Bool
	authenticated  bool
}

type uploadLane struct {
	index  int
	buffer []byte
	filled int
}

func (s *peerConnectionState) attachDataChannel(dc *webrtc.DataChannel) {
	label := dc.Label()
	switch {
	case label == "control":
		s.mu.Lock()
		s.control = dc
		s.mu.Unlock()
		dc.OnMessage(func(message webrtc.DataChannelMessage) {
			if message.IsString {
				s.handleControl(message.Data)
			}
		})
	case strings.HasPrefix(label, "upload-"):
		lane := &uploadLane{index: -1}
		s.mu.Lock()
		s.uploadLanes[label] = lane
		s.mu.Unlock()
		dc.OnMessage(func(message webrtc.DataChannelMessage) {
			if !message.IsString {
				s.handleUploadPart(lane, message.Data)
			}
		})
	case strings.HasPrefix(label, "download-"):
		s.mu.Lock()
		s.downloadDC = dc
		s.mu.Unlock()
	}
}

type peerControlMessage struct {
	Type      string `json:"type"`
	RequestID string `json:"requestId,omitempty"`
	Name      string `json:"name,omitempty"`
	Size      int64  `json:"size,omitempty"`
	ChunkSize int64  `json:"chunkSize,omitempty"`
	SHA256    string `json:"sha256,omitempty"`
	Password  string `json:"password,omitempty"`
	Index     int    `json:"index,omitempty"`
	Message   string `json:"message,omitempty"`
}

func (s *peerConnectionState) handleControl(raw []byte) {
	var message peerControlMessage
	if err := json.Unmarshal(raw, &message); err != nil {
		s.send(map[string]any{"type": "error", "message": "无效的控制消息"})
		return
	}
	switch message.Type {
	case "ping":
		s.send(map[string]any{"type": "pong"})
	case "auth":
		s.handlePeerAuth(message)
	case "init":
		if !s.peerAuthenticated() {
			s.send(map[string]any{"type": "error", "requestId": message.RequestID, "message": "请先验证连接密码"})
			return
		}
		s.handleInit(message)
	case "finalize":
		if !s.peerAuthenticated() {
			s.send(map[string]any{"type": "error", "requestId": message.RequestID, "message": "请先验证连接密码"})
			return
		}
		s.handleFinalize(message)
	case "list":
		if !s.peerAuthenticated() {
			s.send(map[string]any{"type": "error", "requestId": message.RequestID, "message": "请先验证连接密码"})
			return
		}
		files, _, err := s.agent.app.listFiles()
		if err != nil {
			s.send(map[string]any{"type": "error", "requestId": message.RequestID, "message": "读取文件列表失败"})
			return
		}
		s.send(map[string]any{"type": "files", "requestId": message.RequestID, "files": files})
	case "download":
		if !s.peerAuthenticated() {
			s.send(map[string]any{"type": "error", "requestId": message.RequestID, "message": "请先验证连接密码"})
			return
		}
		go s.handleDownload(message)
	case "cancel-download":
		s.downloadCancel.Store(true)
	default:
		s.send(map[string]any{"type": "error", "message": "不支持的控制消息: " + message.Type})
	}
}

func (s *peerConnectionState) peerAuthenticated() bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.authenticated
}

func (s *peerConnectionState) handlePeerAuth(message peerControlMessage) {
	cfg := s.agent.app.cfg
	if len(cfg.ConnectHash) == 0 || len(cfg.ConnectSalt) == 0 || cfg.ConnectIterations <= 0 {
		s.send(map[string]any{
			"type": "error", "requestId": message.RequestID,
			"message": "A 主机尚未设置连接密码，请重新配置主机",
		})
		return
	}
	candidate := pbkdf2.Key(
		[]byte(message.Password), cfg.ConnectSalt, cfg.ConnectIterations, authHashBytes, sha256.New)
	if subtle.ConstantTimeCompare(candidate, cfg.ConnectHash) != 1 {
		s.send(map[string]any{
			"type": "error", "requestId": message.RequestID, "message": "连接密码错误",
		})
		return
	}
	s.mu.Lock()
	s.authenticated = true
	s.mu.Unlock()
	s.send(map[string]any{
		"type": "auth-ok", "requestId": message.RequestID, "hostName": s.agent.hostName(),
	})
}

func (s *peerConnectionState) handleInit(message peerControlMessage) {
	name := sanitizeFileName(message.Name)
	if name == "" || message.Size < 0 || message.Size > s.agent.app.cfg.MaxUpload || !validSHA256(message.SHA256) {
		s.send(map[string]any{"type": "error", "requestId": message.RequestID, "message": "文件信息无效"})
		return
	}
	if item, ok := s.agent.app.fileIndex.Find(message.SHA256, message.Size); ok {
		s.send(map[string]any{
			"type": "init", "requestId": message.RequestID, "instant": true, "file": item,
		})
		return
	}
	session, resumed, err := s.agent.app.uploads.CreateOrResume(
		name, message.Size, p2pChunkSize, message.SHA256)
	if err != nil {
		s.send(map[string]any{"type": "error", "requestId": message.RequestID, "message": err.Error()})
		return
	}
	s.mu.Lock()
	s.upload = session
	s.mu.Unlock()
	status := session.Status()
	status.Resumed = resumed
	s.send(map[string]any{
		"type": "init", "requestId": message.RequestID, "instant": false,
		"upload": status, "wirePartSize": p2pWirePartSize,
	})
}

func (s *peerConnectionState) handleFinalize(message peerControlMessage) {
	s.mu.RLock()
	session := s.upload
	s.mu.RUnlock()
	if session == nil {
		s.send(map[string]any{"type": "error", "requestId": message.RequestID, "message": "没有待完成的上传"})
		return
	}
	status := session.Status()
	if !status.Complete {
		s.send(map[string]any{"type": "error", "requestId": message.RequestID, "message": "仍有分片未接收"})
		return
	}
	result, err := s.agent.app.uploads.Finalize(session, s.agent.app.fileIndex)
	if err != nil {
		s.send(map[string]any{
			"type": "error", "requestId": message.RequestID, "message": "文件校验或写入失败: " + err.Error(),
		})
		s.mu.Lock()
		s.upload = nil
		s.mu.Unlock()
		return
	}
	s.mu.Lock()
	s.upload = nil
	s.mu.Unlock()
	s.send(map[string]any{
		"type": "complete", "requestId": message.RequestID,
		"file": result.File, "sha256": result.File.SHA256, "deduped": result.Deduped,
	})
}

func (s *peerConnectionState) handleUploadPart(lane *uploadLane, raw []byte) {
	if len(raw) < 8 {
		return
	}
	index := int(binary.BigEndian.Uint32(raw[:4]))
	offset := int(binary.BigEndian.Uint32(raw[4:8]))
	data := raw[8:]

	s.mu.RLock()
	session := s.upload
	s.mu.RUnlock()
	if session == nil {
		return
	}
	_, expectedLength, ok := session.ChunkBounds(index)
	if !ok || expectedLength > int64(p2pChunkSize) {
		s.send(map[string]any{"type": "chunk-error", "index": index, "message": "分片编号无效"})
		return
	}
	if lane.index != index {
		lane.index = index
		lane.buffer = make([]byte, int(expectedLength))
		lane.filled = 0
	}
	if offset != lane.filled || len(data) > len(lane.buffer)-lane.filled {
		s.send(map[string]any{"type": "chunk-error", "index": index, "message": "分片顺序错误"})
		return
	}
	copy(lane.buffer[lane.filled:], data)
	lane.filled += len(data)
	if lane.filled != len(lane.buffer) {
		return
	}
	if err := session.WriteChunk(index, int64(index)*p2pChunkSize, lane.buffer); err != nil {
		s.send(map[string]any{"type": "chunk-error", "index": index, "message": err.Error()})
		return
	}
	lane.buffer = nil
	lane.index = -1
	lane.filled = 0
	s.send(map[string]any{"type": "chunk-ack", "index": index})
}

func (s *peerConnectionState) handleDownload(message peerControlMessage) {
	s.downloadCancel.Store(false)
	name := sanitizeFileName(message.Name)
	if name == "" {
		s.send(map[string]any{"type": "error", "requestId": message.RequestID, "message": "文件名无效"})
		return
	}
	filePath := filepath.Join(s.agent.app.storage, name)
	file, err := os.Open(filePath)
	if err != nil {
		s.send(map[string]any{"type": "error", "requestId": message.RequestID, "message": "文件不存在"})
		return
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() {
		s.send(map[string]any{"type": "error", "requestId": message.RequestID, "message": "文件无效"})
		return
	}
	s.downloadMu.Lock()
	defer s.downloadMu.Unlock()
	s.mu.RLock()
	dc := s.downloadDC
	s.mu.RUnlock()
	if dc == nil {
		s.send(map[string]any{"type": "error", "requestId": message.RequestID, "message": "下载通道未建立"})
		return
	}
	s.send(map[string]any{
		"type": "download-start", "requestId": message.RequestID,
		"name": name, "size": info.Size(), "partSize": p2pWirePartSize,
	})
	buffer := make([]byte, p2pWirePartSize)
	for index := 0; ; index++ {
		if s.downloadCancel.Load() {
			s.send(map[string]any{
				"type": "error", "requestId": message.RequestID, "message": "下载已取消",
			})
			return
		}
		count, readErr := file.Read(buffer)
		if count > 0 {
			frame := make([]byte, 4+count)
			binary.BigEndian.PutUint32(frame[:4], uint32(index))
			copy(frame[4:], buffer[:count])
			for dc.BufferedAmount() > 2<<20 {
				select {
				case <-s.agent.ctx.Done():
					return
				case <-time.After(10 * time.Millisecond):
				}
			}
			if err := dc.Send(frame); err != nil {
				s.send(map[string]any{"type": "error", "requestId": message.RequestID, "message": "下载通道中断"})
				return
			}
		}
		if readErr != nil {
			if !errors.Is(readErr, io.EOF) {
				s.send(map[string]any{"type": "error", "requestId": message.RequestID, "message": "读取文件失败"})
				return
			}
			break
		}
	}
	for dc.BufferedAmount() > 2<<20 {
		select {
		case <-s.agent.ctx.Done():
			return
		case <-time.After(10 * time.Millisecond):
		}
	}
	endMarker := make([]byte, 4)
	binary.BigEndian.PutUint32(endMarker, 0xFFFFFFFF)
	if err := dc.Send(endMarker); err != nil {
		s.send(map[string]any{"type": "error", "requestId": message.RequestID, "message": "下载通道中断"})
		return
	}
	s.send(map[string]any{"type": "download-done", "requestId": message.RequestID, "name": name})
}

func (s *peerConnectionState) send(value any) {
	raw, err := json.Marshal(value)
	if err != nil {
		return
	}
	s.mu.RLock()
	dc := s.control
	s.mu.RUnlock()
	if dc == nil {
		return
	}
	s.sendMu.Lock()
	defer s.sendMu.Unlock()
	_ = dc.SendText(string(raw))
}

func loadOrCreateRoom(storage string) (string, error) {
	roomPath := filepath.Join(storage, ".room-id")
	if raw, err := os.ReadFile(roomPath); err == nil {
		room := strings.TrimSpace(string(raw))
		if len(room) >= 16 {
			return room, nil
		}
	}
	var token [16]byte
	if _, err := rand.Read(token[:]); err != nil {
		return "", err
	}
	room := hex.EncodeToString(token[:])
	if err := os.WriteFile(roomPath, []byte(room+"\n"), 0o600); err != nil {
		return "", err
	}
	return room, nil
}
