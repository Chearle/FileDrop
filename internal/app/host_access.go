package app

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

const (
	hostTokenHeader     = "X-FileDrop-Host-Token"
	hostAccessKeyLength = 48
)

type hostTokenRecord struct {
	RoomID    string    `json:"roomId"`
	HostName  string    `json:"hostName"`
	CreatedAt time.Time `json:"createdAt"`
}

type hostTokenFile struct {
	mu    sync.Mutex
	path  string
	items map[string]hostTokenRecord
}

func openHostTokenFile(path string) (*hostTokenFile, error) {
	store := &hostTokenFile{path: path, items: make(map[string]hostTokenRecord)}
	raw, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return store, nil
		}
		return nil, err
	}
	if len(raw) > 0 {
		_ = json.Unmarshal(raw, &store.items)
	}
	return store, nil
}

func tokenDigest(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

func (s *hostTokenFile) lookup(token string) (hostTokenRecord, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	record, ok := s.items[tokenDigest(token)]
	return record, ok
}

func (s *hostTokenFile) add(token string, record hostTokenRecord) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.items[tokenDigest(token)] = record
	return writeJSONAtomic(s.path, s.items)
}

func (s *hostTokenFile) remove(token string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.items, tokenDigest(token))
	_ = writeJSONAtomic(s.path, s.items)
}

func newHostAccessKey() (string, error) {
	raw := make([]byte, hostAccessKeyLength/2)
	if _, err := rand.Read(raw); err != nil {
		return "", err
	}
	return hex.EncodeToString(raw), nil
}

func newHostToken() (string, error) {
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		return "", err
	}
	return hex.EncodeToString(raw), nil
}

func newRoomID() (string, error) {
	raw := make([]byte, 16)
	if _, err := rand.Read(raw); err != nil {
		return "", err
	}
	return hex.EncodeToString(raw), nil
}

func hostKeyMatches(expected, provided string) bool {
	if expected == "" || provided == "" || len(expected) != len(provided) {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(expected), []byte(provided)) == 1
}

func hostRequestPath(path string) bool {
	switch path {
	case "/api/signaling/host", "/api/signaling/answer", "/api/ice":
		return true
	default:
		return false
	}
}

func (s *Server) validHostRequest(r *http.Request) bool {
	if s.cfg.Mode != "signal" || s.hostTokens == nil || !hostRequestPath(r.URL.Path) {
		return false
	}
	record, ok := s.hostTokens.lookup(r.Header.Get(hostTokenHeader))
	if !ok {
		return false
	}
	roomID := r.URL.Query().Get("room")
	return roomID != "" && roomID == record.RoomID
}

func loopbackRequest(r *http.Request) bool {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		host = r.RemoteAddr
	}
	ip := net.ParseIP(strings.Trim(host, "[]"))
	return ip != nil && ip.IsLoopback()
}

type hostEnrollment struct {
	HostToken string `json:"hostToken"`
	RoomID    string `json:"roomId"`
	HostName  string `json:"hostName"`
}

type hostEnrollmentRequest struct {
	Key  string `json:"key"`
	Host string `json:"hostName"`
}

func (s *Server) handleHostEnroll(w http.ResponseWriter, r *http.Request) {
	var request hostEnrollmentRequest
	defer r.Body.Close()
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10)).Decode(&request); err != nil {
		writeError(w, http.StatusBadRequest, "接入请求格式不正确")
		return
	}
	request.Key = strings.TrimSpace(request.Key)
	if !hostKeyMatches(s.cfg.HostAccessKey, request.Key) {
		writeError(w, http.StatusUnauthorized, "A 接入 Key 无效或已被使用")
		return
	}

	token, err := newHostToken()
	if err != nil {
		writeError(w, http.StatusInternalServerError, "无法生成 A 设备 Token")
		return
	}
	roomID, err := newRoomID()
	if err != nil {
		writeError(w, http.StatusInternalServerError, "无法生成主机房间")
		return
	}
	hostName := sanitizeHostName(request.Host)
	record := hostTokenRecord{RoomID: roomID, HostName: hostName, CreatedAt: time.Now().UTC()}

	s.hostMu.Lock()
	defer s.hostMu.Unlock()
	if !hostKeyMatches(s.cfg.HostAccessKey, request.Key) {
		writeError(w, http.StatusUnauthorized, "A 接入 Key 已被使用")
		return
	}
	if err := s.hostTokens.add(token, record); err != nil {
		writeError(w, http.StatusInternalServerError, "无法保存 A 接入凭据")
		return
	}
	newKey, err := newHostAccessKey()
	if err != nil {
		s.hostTokens.remove(token)
		writeError(w, http.StatusInternalServerError, "无法刷新 A 接入 Key")
		return
	}
	if err := s.saveHostAccessKey(newKey); err != nil {
		s.hostTokens.remove(token)
		writeError(w, http.StatusInternalServerError, "无法刷新 A 接入 Key")
		return
	}
	s.cfg.HostAccessKey = newKey
	writeJSON(w, http.StatusOK, hostEnrollment{
		HostToken: token, RoomID: roomID, HostName: hostName,
	})
}

func (s *Server) saveHostAccessKey(key string) error {
	if s.cfg.ConfigFile == "" {
		return nil
	}
	raw, err := os.ReadFile(s.cfg.ConfigFile)
	if err != nil {
		return err
	}
	var saved savedConfig
	if err := json.Unmarshal(raw, &saved); err != nil {
		return err
	}
	saved.HostAccessKey = key
	return saveConfig(s.cfg.ConfigFile, saved)
}

func sanitizeHostName(name string) string {
	name = strings.TrimSpace(name)
	if name == "" {
		name, _ = os.Hostname()
	}
	if name == "" {
		name = "FileDrop 主机"
	}
	if len([]rune(name)) > 80 {
		name = string([]rune(name)[:80])
	}
	return name
}

func parseHostAccessInput(signalInput, key string) (string, string) {
	signalInput = strings.TrimSpace(signalInput)
	key = strings.TrimSpace(key)
	if parsed, err := http.NewRequest(http.MethodGet, normalizeURL(signalInput), nil); err == nil {
		queryKey := parsed.URL.Query().Get("key")
		if queryKey == "" {
			queryKey = parsed.URL.Query().Get("hostKey")
		}
		if queryKey != "" {
			key = queryKey
			parsed.URL.RawQuery = ""
			parsed.URL.Fragment = ""
			signalInput = strings.TrimRight(parsed.URL.Scheme+"://"+parsed.URL.Host, "/")
		}
	}
	return normalizeURL(signalInput), key
}

func parseHostAccessKey(link string) (string, string, error) {
	signalURL, key := parseHostAccessInput(link, "")
	if signalURL == "" || key == "" {
		return "", "", errors.New("链接中缺少 C 地址或 A 接入 Key")
	}
	return signalURL, key, nil
}

func enrollHost(signalURL, key, hostName string) (hostEnrollment, error) {
	raw, _ := json.Marshal(hostEnrollmentRequest{Key: key, Host: hostName})
	request, err := http.NewRequest(http.MethodPost, signalURL+"/api/host/enroll", strings.NewReader(string(raw)))
	if err != nil {
		return hostEnrollment{}, fmt.Errorf("C 地址格式无效：%w", err)
	}
	request.Header.Set("Content-Type", "application/json")
	client := &http.Client{Timeout: 12 * time.Second}
	response, err := client.Do(request)
	if err != nil {
		return hostEnrollment{}, fmt.Errorf("无法连接 C（%s）：%w", signalURL, err)
	}
	defer response.Body.Close()
	if response.StatusCode == http.StatusUnauthorized {
		return hostEnrollment{}, errors.New("A 接入 Key 无效或已被使用，请从 C 本机页面复制最新 Key")
	}
	if response.StatusCode != http.StatusOK {
		return hostEnrollment{}, fmt.Errorf("C 接入失败（HTTP %d）", response.StatusCode)
	}
	var enrollment hostEnrollment
	if err := json.NewDecoder(response.Body).Decode(&enrollment); err != nil {
		return hostEnrollment{}, err
	}
	if enrollment.HostToken == "" || enrollment.RoomID == "" {
		return hostEnrollment{}, errors.New("C 返回的接入凭据无效")
	}
	return enrollment, nil
}

func (s *Server) hostAccessInfo(r *http.Request) map[string]any {
	s.hostMu.Lock()
	defer s.hostMu.Unlock()
	if s.cfg.Mode != "signal" || !loopbackRequest(r) || s.cfg.HostAccessKey == "" {
		return nil
	}
	info := map[string]any{
		"key": s.cfg.HostAccessKey,
	}
	if s.cfg.PublicIP != "" {
		info["link"] = fmt.Sprintf(
			"http://%s:%d/host-access?key=%s",
			s.cfg.PublicIP, 7066, s.cfg.HostAccessKey,
		)
	}
	return info
}

func fileExists(path string) bool {
	_, err := os.Stat(filepath.Clean(path))
	return err == nil
}
