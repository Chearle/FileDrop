package app

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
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

	webui "filedrop/web"

	"golang.org/x/crypto/pbkdf2"
)

const (
	authCookieName   = "filedrop_session"
	authIterations   = 310000
	authSessionLife  = 12 * time.Hour
	authMaxFailures  = 5
	authBlockPeriod  = 30 * time.Second
	authPasswordMin  = 8
	authSaltBytes    = 16
	authHashBytes    = 32
	authSessionBytes = 32
)

type authFile struct {
	Version    int    `json:"version"`
	Salt       string `json:"salt"`
	Hash       string `json:"hash"`
	Iterations int    `json:"iterations"`
	CreatedAt  string `json:"createdAt"`
}

type authSession struct {
	Expires time.Time
}

type authAttempt struct {
	Failures    int
	BlockedTill time.Time
}

type AuthManager struct {
	mu         sync.Mutex
	salt       []byte
	hash       []byte
	iterations int
	sessions   map[string]authSession
	attempts   map[string]authAttempt
}

func NewAuthManager(storage, initialPassword string) (*AuthManager, error) {
	path := filepath.Join(storage, ".auth.json")
	raw, err := os.ReadFile(path)
	if err == nil {
		var stored authFile
		if err := json.Unmarshal(raw, &stored); err != nil {
			return nil, fmt.Errorf("读取密码配置失败：%w", err)
		}
		salt, err := base64.RawStdEncoding.DecodeString(stored.Salt)
		if err != nil {
			return nil, errors.New("密码配置中的盐值无效")
		}
		hash, err := base64.RawStdEncoding.DecodeString(stored.Hash)
		if err != nil || len(hash) != authHashBytes {
			return nil, errors.New("密码配置中的哈希无效")
		}
		if stored.Iterations < 100000 {
			return nil, errors.New("密码配置中的迭代次数无效")
		}
		return &AuthManager{
			salt: salt, hash: hash, iterations: stored.Iterations,
			sessions: make(map[string]authSession), attempts: make(map[string]authAttempt),
		}, nil
	}
	if !os.IsNotExist(err) {
		return nil, fmt.Errorf("读取密码配置失败：%w", err)
	}
	if len([]rune(initialPassword)) < authPasswordMin {
		return nil, fmt.Errorf("首次启动必须设置至少 %d 位访问密码", authPasswordMin)
	}
	salt := make([]byte, authSaltBytes)
	if _, err := rand.Read(salt); err != nil {
		return nil, err
	}
	hash := pbkdf2.Key([]byte(initialPassword), salt, authIterations, authHashBytes, sha256.New)
	stored := authFile{
		Version:    1,
		Salt:       base64.RawStdEncoding.EncodeToString(salt),
		Hash:       base64.RawStdEncoding.EncodeToString(hash),
		Iterations: authIterations,
		CreatedAt:  time.Now().UTC().Format(time.RFC3339),
	}
	if err := writeJSONAtomic(path, stored); err != nil {
		return nil, fmt.Errorf("保存密码配置失败：%w", err)
	}
	return &AuthManager{
		salt: salt, hash: hash, iterations: authIterations,
		sessions: make(map[string]authSession), attempts: make(map[string]authAttempt),
	}, nil
}

func (a *AuthManager) Authenticate(password string) bool {
	candidate := pbkdf2.Key([]byte(password), a.salt, a.iterations, authHashBytes, sha256.New)
	return subtle.ConstantTimeCompare(candidate, a.hash) == 1
}

func (a *AuthManager) NewSession() (string, time.Time, error) {
	raw := make([]byte, authSessionBytes)
	if _, err := rand.Read(raw); err != nil {
		return "", time.Time{}, err
	}
	token := base64.RawURLEncoding.EncodeToString(raw)
	expires := time.Now().Add(authSessionLife)
	a.mu.Lock()
	a.sessions[token] = authSession{Expires: expires}
	a.mu.Unlock()
	return token, expires, nil
}

func (a *AuthManager) SessionValid(token string) bool {
	if token == "" {
		return false
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	session, ok := a.sessions[token]
	if !ok {
		return false
	}
	if time.Now().After(session.Expires) {
		delete(a.sessions, token)
		return false
	}
	return true
}

func (a *AuthManager) DeleteSession(token string) {
	a.mu.Lock()
	delete(a.sessions, token)
	a.mu.Unlock()
}

func (a *AuthManager) LoginAllowed(remote string) (bool, time.Duration) {
	host, _, _ := net.SplitHostPort(remote)
	if host == "" {
		host = remote
	}
	now := time.Now()
	a.mu.Lock()
	defer a.mu.Unlock()
	attempt := a.attempts[host]
	if now.Before(attempt.BlockedTill) {
		return false, time.Until(attempt.BlockedTill)
	}
	return true, 0
}

func (a *AuthManager) RecordFailure(remote string) {
	host, _, _ := net.SplitHostPort(remote)
	if host == "" {
		host = remote
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	attempt := a.attempts[host]
	if time.Now().After(attempt.BlockedTill) {
		attempt.Failures = 0
	}
	attempt.Failures++
	if attempt.Failures >= authMaxFailures {
		attempt.BlockedTill = time.Now().Add(authBlockPeriod)
		attempt.Failures = 0
	}
	a.attempts[host] = attempt
}

func (a *AuthManager) RecordSuccess(remote string) {
	host, _, _ := net.SplitHostPort(remote)
	if host == "" {
		host = remote
	}
	a.mu.Lock()
	delete(a.attempts, host)
	a.mu.Unlock()
}

func sessionToken(r *http.Request) string {
	cookie, err := r.Cookie(authCookieName)
	if err != nil {
		return ""
	}
	return cookie.Value
}

func (s *Server) authenticated(r *http.Request) bool {
	return s.auth == nil || s.auth.SessionValid(sessionToken(r))
}

func (s *Server) authGate(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if s.validHostRequest(r) {
			next.ServeHTTP(w, r)
			return
		}
		if s.auth == nil || s.authenticated(r) {
			next.ServeHTTP(w, r)
			return
		}
		if isPublicAuthPath(r.URL.Path) {
			next.ServeHTTP(w, r)
			return
		}
		if strings.HasPrefix(r.URL.Path, "/api/") || strings.HasPrefix(r.URL.Path, "/files/") {
			writeError(w, http.StatusUnauthorized, "请先登录")
			return
		}
		s.serveLoginPage(w, r)
	})
}

func isPublicAuthPath(path string) bool {
	switch path {
	case "/api/login", "/api/auth/status", "/api/host/enroll",
		"/login", "/login.html", "/login.js", "/styles.css", "/favicon.ico":
		return true
	}
	return false
}

func (s *Server) serveLoginPage(w http.ResponseWriter, r *http.Request) {
	data, err := webui.Files.ReadFile("login.html")
	if err != nil {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(data)
}

func (s *Server) handleLogin(w http.ResponseWriter, r *http.Request) {
	if s.auth == nil {
		writeJSON(w, http.StatusOK, map[string]bool{"authenticated": true})
		return
	}
	if allowed, wait := s.auth.LoginAllowed(r.RemoteAddr); !allowed {
		w.Header().Set("Retry-After", fmt.Sprintf("%.0f", wait.Seconds()))
		writeError(w, http.StatusTooManyRequests, "登录失败次数过多，请稍后再试")
		return
	}
	var request struct {
		Password string `json:"password"`
	}
	if err := decodeJSON(r, &request); err != nil {
		writeError(w, http.StatusBadRequest, "请求格式不正确")
		return
	}
	if !s.auth.Authenticate(request.Password) {
		s.auth.RecordFailure(r.RemoteAddr)
		writeError(w, http.StatusUnauthorized, "密码错误")
		return
	}
	s.auth.RecordSuccess(r.RemoteAddr)
	token, expires, err := s.auth.NewSession()
	if err != nil {
		writeError(w, http.StatusInternalServerError, "创建登录会话失败")
		return
	}
	secure := r.TLS != nil || strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https")
	http.SetCookie(w, &http.Cookie{
		Name: authCookieName, Value: token, Path: "/", Expires: expires,
		MaxAge: int(authSessionLife.Seconds()), HttpOnly: true,
		SameSite: http.SameSiteStrictMode, Secure: secure,
	})
	writeJSON(w, http.StatusOK, map[string]bool{"authenticated": true})
}

func (s *Server) handleAuthStatus(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]bool{"authenticated": s.authenticated(r)})
}

func (s *Server) handleLogout(w http.ResponseWriter, r *http.Request) {
	if s.auth != nil {
		s.auth.DeleteSession(sessionToken(r))
	}
	http.SetCookie(w, &http.Cookie{
		Name: authCookieName, Value: "", Path: "/", MaxAge: -1, HttpOnly: true,
		SameSite: http.SameSiteStrictMode,
	})
	writeJSON(w, http.StatusOK, map[string]bool{"authenticated": false})
}
