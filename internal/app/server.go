package app

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"mime"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	webui "filedrop/web"
)

type Server struct {
	cfg        Config
	storage    string
	runtime    string
	uploads    *UploadStore
	fileIndex  *FileIndex
	signaling  *SignalingServer
	turn       *TurnService
	p2p        *PeerAgent
	auth       *AuthManager
	hostMu     sync.Mutex
	hostTokens *hostTokenFile
	handler    http.Handler
}

func NewServer(cfg Config) (*Server, error) {
	if cfg.ChunkSize < 1<<20 {
		cfg.ChunkSize = 8 << 20
	}
	if cfg.ChunkSize > 64<<20 {
		cfg.ChunkSize = 64 << 20
	}
	if cfg.MaxUpload <= 0 {
		cfg.MaxUpload = 1 << 40
	}
	storage, err := filepath.Abs(cfg.StorageDir)
	if err != nil {
		return nil, fmt.Errorf("resolve storage directory: %w", err)
	}
	if err := os.MkdirAll(storage, 0o750); err != nil {
		return nil, fmt.Errorf("create storage directory: %w", err)
	}
	runtimeDir := cfg.RuntimeDir
	if runtimeDir == "" {
		runtimeDir = storage
	}
	runtimeDir, err = filepath.Abs(runtimeDir)
	if err != nil {
		return nil, fmt.Errorf("解析运行状态目录失败：%w", err)
	}
	if err := os.MkdirAll(runtimeDir, 0o750); err != nil {
		return nil, fmt.Errorf("创建运行状态目录失败：%w", err)
	}
	migrateLegacyState(storage, runtimeDir)
	index, err := OpenFileIndex(filepath.Join(runtimeDir, ".file-index.json"), storage)
	if err != nil {
		return nil, err
	}
	uploads, err := OpenUploadStore(filepath.Join(runtimeDir, ".uploads"), storage, cfg.MaxUpload)
	if err != nil {
		return nil, err
	}

	app := &Server{
		cfg:       cfg,
		storage:   storage,
		runtime:   runtimeDir,
		uploads:   uploads,
		fileIndex: index,
	}
	if cfg.Mode == "signal" && !cfg.DisableAuthForTest {
		app.auth, err = NewAuthManager(runtimeDir, cfg.AccessPassword)
		if err != nil {
			return nil, err
		}
	}
	app.signaling = NewSignalingServer()
	if cfg.Mode == "signal" {
		app.turn, err = NewTurnService(cfg)
		if err != nil {
			return nil, err
		}
		app.hostTokens, err = openHostTokenFile(filepath.Join(runtimeDir, ".host-tokens.json"))
		if err != nil {
			return nil, fmt.Errorf("读取 A 接入凭据失败：%w", err)
		}
	}
	app.handler = app.routes()
	return app, nil
}

func (s *Server) Handler() http.Handler {
	return securityHeaders(s.handler)
}

func (s *Server) StorageDir() string {
	return s.storage
}

func (s *Server) Start() {
	if s.cfg.Mode == "host" {
		s.p2p = NewPeerAgent(s)
		if err := s.p2p.Start(); err != nil {
			log.Printf("P2P agent: %v", err)
		}
	}
}

func (s *Server) Close() {
	if s.turn != nil {
		s.turn.Close()
	}
	if s.p2p != nil {
		s.p2p.Close()
	}
}

func (s *Server) JoinURL() string {
	if s.p2p == nil {
		return ""
	}
	return s.p2p.JoinURL()
}

func (s *Server) routes() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/info", s.handleInfo)
	mux.HandleFunc("POST /api/login", s.handleLogin)
	mux.HandleFunc("POST /api/logout", s.handleLogout)
	mux.HandleFunc("GET /api/auth/status", s.handleAuthStatus)
	mux.HandleFunc("POST /api/host/enroll", s.handleHostEnroll)
	mux.HandleFunc("GET /login", s.serveLoginPage)
	mux.HandleFunc("GET /api/files", s.handleListFiles)
	mux.HandleFunc("POST /api/files/check", s.handleCheckFile)
	mux.HandleFunc("GET /api/signaling/status", s.handleSignalStatus)
	mux.HandleFunc("GET /api/hosts", s.handleHostList)
	mux.HandleFunc("GET /api/ice", s.handleICE)
	mux.HandleFunc("GET /api/signaling/host", s.handleSignalHost)
	mux.HandleFunc("POST /api/signaling/offer", s.handleSignalOffer)
	mux.HandleFunc("POST /api/signaling/answer", s.handleSignalAnswerPost)
	mux.HandleFunc("GET /api/signaling/answer", s.handleSignalAnswerGet)
	mux.HandleFunc("POST /api/uploads", s.handleCreateUpload)
	mux.HandleFunc("GET /api/uploads/{id}", s.handleUploadStatus)
	mux.HandleFunc("PATCH /api/uploads/{id}/chunks/{index}", s.handleUploadChunk)
	mux.HandleFunc("POST /api/uploads/{id}/finalize", s.handleFinalizeUpload)
	mux.HandleFunc("GET /files/{name}", s.handleDownload)

	fileServer := http.FileServer(http.FS(webui.Files))
	mux.HandleFunc("GET /{$}", s.handleIndex)
	mux.Handle("GET /", fileServer)
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer func() {
			if recovered := recover(); recovered != nil {
				log.Printf("panic serving %s %s: %v", r.Method, r.URL.Path, recovered)
				writeError(w, http.StatusInternalServerError, "服务器内部错误")
			}
		}()
		mux.ServeHTTP(w, r)
	})
	return s.authGate(handler)
}

func securityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Referrer-Policy", "no-referrer")
		w.Header().Set("X-Frame-Options", "DENY")
		w.Header().Set("Permissions-Policy", "camera=(), microphone=(), geolocation=()")
		next.ServeHTTP(w, r)
	})
}

func (s *Server) handleInfo(w http.ResponseWriter, r *http.Request) {
	payload := map[string]any{
		"mode":          s.cfg.Mode,
		"chunkSize":     s.cfg.ChunkSize,
		"maxUpload":     s.cfg.MaxUpload,
		"maxParallel":   6,
		"instantUpload": true,
		"tls":           s.cfg.TLSCert != "",
		"authEnabled":   s.auth != nil,
	}
	if s.p2p != nil {
		payload["peer"] = s.p2p.Status()
	}
	if hostAccess := s.hostAccessInfo(r); hostAccess != nil {
		payload["hostAccess"] = hostAccess
	}
	writeJSON(w, http.StatusOK, payload)
}

func (s *Server) handleIndex(w http.ResponseWriter, r *http.Request) {
	name := "index.html"
	if s.cfg.Mode == "signal" {
		name = "remote.html"
	}
	data, err := webui.Files.ReadFile(name)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache")
	http.ServeContent(w, r, name, time.Time{}, bytes.NewReader(data))
}

type fileListItem struct {
	Name       string    `json:"name"`
	Size       int64     `json:"size"`
	ModifiedAt time.Time `json:"modifiedAt"`
	URL        string    `json:"url"`
	SHA256     string    `json:"sha256,omitempty"`
}

func (s *Server) handleListFiles(w http.ResponseWriter, _ *http.Request) {
	files, total, err := s.listFiles()
	if err != nil {
		writeError(w, http.StatusInternalServerError, "读取存储目录失败")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"files":      files,
		"totalBytes": total,
	})
}

func (s *Server) listFiles() ([]fileListItem, int64, error) {
	entries, err := os.ReadDir(s.storage)
	if err != nil {
		return nil, 0, err
	}
	files := make([]fileListItem, 0)
	var total int64
	for _, entry := range entries {
		if entry.IsDir() || strings.HasPrefix(entry.Name(), ".") {
			continue
		}
		info, err := entry.Info()
		if err != nil || !info.Mode().IsRegular() {
			continue
		}
		name := entry.Name()
		files = append(files, fileListItem{
			Name:       name,
			Size:       info.Size(),
			ModifiedAt: info.ModTime(),
			URL:        "/files/" + url.PathEscape(name),
			SHA256:     s.fileIndex.SHAFor(name),
		})
		total += info.Size()
	}
	sort.Slice(files, func(i, j int) bool {
		return files[i].ModifiedAt.After(files[j].ModifiedAt)
	})
	return files, total, nil
}

type checkFileRequest struct {
	SHA256 string `json:"sha256"`
	Size   int64  `json:"size"`
}

func (s *Server) handleCheckFile(w http.ResponseWriter, r *http.Request) {
	var req checkFileRequest
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "请求格式不正确")
		return
	}
	if !validSHA256(req.SHA256) || req.Size < 0 {
		writeError(w, http.StatusBadRequest, "文件哈希或大小不正确")
		return
	}
	item, ok := s.fileIndex.Find(req.SHA256, req.Size)
	writeJSON(w, http.StatusOK, map[string]any{
		"exists": ok,
		"file":   item,
	})
}

func (s *Server) handleDownload(w http.ResponseWriter, r *http.Request) {
	name := sanitizeFileName(r.PathValue("name"))
	if name == "" {
		http.NotFound(w, r)
		return
	}
	filePath := filepath.Join(s.storage, name)
	info, err := os.Stat(filePath)
	if err != nil || !info.Mode().IsRegular() {
		http.NotFound(w, r)
		return
	}
	file, err := os.Open(filePath)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	defer file.Close()

	if value := mime.FormatMediaType("attachment", map[string]string{"filename": name}); value != "" {
		w.Header().Set("Content-Disposition", value)
	}
	w.Header().Set("Cache-Control", "private, no-cache")
	http.ServeContent(w, r, name, info.ModTime(), file)
}

type createUploadRequest struct {
	Name      string `json:"name"`
	Size      int64  `json:"size"`
	ChunkSize int64  `json:"chunkSize"`
	SHA256    string `json:"sha256"`
}

type uploadStatus struct {
	ID             string    `json:"id"`
	Name           string    `json:"name"`
	Size           int64     `json:"size"`
	ChunkSize      int64     `json:"chunkSize"`
	TotalChunks    int       `json:"totalChunks"`
	ReceivedChunks []int     `json:"receivedChunks"`
	ReceivedBytes  int64     `json:"receivedBytes"`
	Complete       bool      `json:"complete"`
	CreatedAt      time.Time `json:"createdAt"`
	UpdatedAt      time.Time `json:"updatedAt"`
	Resumed        bool      `json:"resumed"`
}

type createUploadResponse struct {
	Instant bool          `json:"instant"`
	File    *fileListItem `json:"file,omitempty"`
	Upload  *uploadStatus `json:"upload,omitempty"`
}

func (s *Server) handleCreateUpload(w http.ResponseWriter, r *http.Request) {
	var req createUploadRequest
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "请求格式不正确")
		return
	}
	req.Name = sanitizeFileName(req.Name)
	if req.Name == "" {
		writeError(w, http.StatusBadRequest, "文件名不能为空")
		return
	}
	if req.Size < 0 || req.Size > s.cfg.MaxUpload {
		writeError(w, http.StatusRequestEntityTooLarge, "文件大小超出服务端限制")
		return
	}
	if !validSHA256(req.SHA256) {
		writeError(w, http.StatusBadRequest, "缺少有效的 SHA-256")
		return
	}

	if item, ok := s.fileIndex.Find(req.SHA256, req.Size); ok {
		writeJSON(w, http.StatusOK, createUploadResponse{Instant: true, File: &item})
		return
	}

	session, resumed, err := s.uploads.CreateOrResume(req.Name, req.Size, req.ChunkSize, req.SHA256)
	if err != nil {
		log.Printf("create upload: %v", err)
		writeError(w, http.StatusInternalServerError, "创建上传任务失败")
		return
	}
	status := session.Status()
	status.Resumed = resumed
	writeJSON(w, http.StatusOK, createUploadResponse{Upload: &status})
}

func (s *Server) handleUploadStatus(w http.ResponseWriter, r *http.Request) {
	session, ok := s.uploads.Get(r.PathValue("id"))
	if !ok {
		writeError(w, http.StatusNotFound, "上传任务不存在或已完成")
		return
	}
	status := session.Status()
	writeJSON(w, http.StatusOK, status)
}

func (s *Server) handleUploadChunk(w http.ResponseWriter, r *http.Request) {
	session, ok := s.uploads.Get(r.PathValue("id"))
	if !ok {
		writeError(w, http.StatusNotFound, "上传任务不存在或已完成")
		return
	}
	index, err := parseChunkIndex(r.PathValue("index"))
	if err != nil {
		writeError(w, http.StatusBadRequest, "分片编号不正确")
		return
	}
	offset, expectedLength, ok := session.ChunkBounds(index)
	if !ok {
		writeError(w, http.StatusBadRequest, "分片编号超出范围")
		return
	}

	body := http.MaxBytesReader(w, r.Body, expectedLength+1)
	data, err := io.ReadAll(body)
	if err != nil {
		writeError(w, http.StatusBadRequest, "读取分片失败")
		return
	}
	if int64(len(data)) != expectedLength {
		writeError(w, http.StatusBadRequest,
			fmt.Sprintf("分片长度不正确：需要 %d 字节，收到 %d 字节", expectedLength, len(data)))
		return
	}
	if err := session.WriteChunk(index, offset, data); err != nil {
		if errors.Is(err, errUploadFinalizing) {
			writeError(w, http.StatusConflict, "文件正在完成校验")
			return
		}
		log.Printf("write chunk %s/%d: %v", session.ID(), index, err)
		writeError(w, http.StatusInternalServerError, "写入分片失败")
		return
	}
	w.Header().Set("X-Upload-Received", "true")
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handleFinalizeUpload(w http.ResponseWriter, r *http.Request) {
	session, ok := s.uploads.Get(r.PathValue("id"))
	if !ok {
		writeError(w, http.StatusNotFound, "上传任务不存在或已完成")
		return
	}
	status := session.Status()
	if !status.Complete {
		writeJSON(w, http.StatusConflict, map[string]any{
			"error":         "仍有分片未上传",
			"receivedBytes": status.ReceivedBytes,
			"size":          status.Size,
		})
		return
	}

	finalized, err := s.uploads.Finalize(session, s.fileIndex)
	if err != nil {
		var hashErr *hashMismatchError
		if errors.As(err, &hashErr) {
			writeJSON(w, http.StatusUnprocessableEntity, map[string]any{
				"error":    "文件 SHA-256 校验失败",
				"expected": hashErr.Expected,
				"actual":   hashErr.Actual,
			})
			return
		}
		log.Printf("finalize upload %s: %v", session.ID(), err)
		writeError(w, http.StatusInternalServerError, "完成上传失败")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"file":     finalized.File,
		"sha256":   finalized.File.SHA256,
		"deduped":  finalized.Deduped,
		"verified": true,
	})
}

func decodeJSON(r *http.Request, destination any) error {
	defer r.Body.Close()
	decoder := json.NewDecoder(io.LimitReader(r.Body, 1<<20))
	decoder.DisallowUnknownFields()
	return decoder.Decode(destination)
}

func writeJSON(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	if err := json.NewEncoder(w).Encode(value); err != nil {
		log.Printf("write JSON response: %v", err)
	}
}

func writeError(w http.ResponseWriter, status int, message string) {
	writeJSON(w, status, map[string]string{"error": message})
}

func validSHA256(value string) bool {
	if len(value) != sha256.Size*2 {
		return false
	}
	_, err := hex.DecodeString(value)
	return err == nil
}

func sanitizeFileName(name string) string {
	name = strings.ReplaceAll(name, "\\", "/")
	name = path.Base(name)
	name = strings.Map(func(r rune) rune {
		switch {
		case r < 32 || r == 127:
			return -1
		case strings.ContainsRune(`<>:"/\|?*`, r):
			return '_'
		default:
			return r
		}
	}, name)
	name = strings.Trim(name, " .")
	if name == "" || name == "." || name == ".." {
		return ""
	}
	reserved := map[string]bool{
		"CON": true, "PRN": true, "AUX": true, "NUL": true,
		"COM1": true, "COM2": true, "COM3": true, "COM4": true, "COM5": true,
		"COM6": true, "COM7": true, "COM8": true, "COM9": true,
		"LPT1": true, "LPT2": true, "LPT3": true, "LPT4": true, "LPT5": true,
		"LPT6": true, "LPT7": true, "LPT8": true, "LPT9": true,
	}
	stem := strings.ToUpper(strings.TrimSuffix(name, filepath.Ext(name)))
	if reserved[stem] {
		name = "_" + name
	}
	if len([]rune(name)) > 180 {
		ext := filepath.Ext(name)
		base := []rune(strings.TrimSuffix(name, ext))
		extRunes := []rune(ext)
		maxBase := 180 - len(extRunes)
		if maxBase < 1 {
			maxBase = 1
			extRunes = nil
		}
		if len(base) > maxBase {
			base = base[:maxBase]
		}
		name = string(base) + string(extRunes)
	}
	return name
}
