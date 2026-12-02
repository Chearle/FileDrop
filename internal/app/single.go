package app

import (
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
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

const configFileName = "filedrop-config.json"

type savedConfig struct {
	Version                 int    `json:"version"`
	Role                    string `json:"role"`
	RoomID                  string `json:"roomId,omitempty"`
	SignalURL               string `json:"signalUrl,omitempty"`
	PublicIP                string `json:"publicIp,omitempty"`
	StorageDir              string `json:"storageDir,omitempty"`
	EncryptedSignalPassword string `json:"encryptedSignalPassword,omitempty"`
	HostName                string `json:"hostName,omitempty"`
	ConnectSalt             []byte `json:"connectSalt,omitempty"`
	ConnectHash             []byte `json:"connectHash,omitempty"`
	ConnectIterations       int    `json:"connectIterations,omitempty"`
	HostAccessKey           string `json:"hostAccessKey,omitempty"`
	HostToken               string `json:"hostToken,omitempty"`
}

func executableDir() (string, error) {
	executable, err := executablePath()
	if err != nil {
		return "", err
	}
	return filepath.Dir(executable), nil
}

func executablePath() (string, error) {
	return os.Executable()
}

func storageDirForMode(base, mode string) string {
	if mode == "signal" {
		return filepath.Join(base, "data-signal")
	}
	return filepath.Join(base, "data")
}

func runtimeDirForMode(base, mode string) string {
	if mode == "signal" {
		return filepath.Join(base, "filedrop-signal-data")
	}
	return filepath.Join(base, "filedrop-data")
}

func configPathForExecutable() (string, error) {
	base, err := executableDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(base, configFileName), nil
}

func runDefaultLauncher() error {
	configPath, err := configPathForExecutable()
	if err != nil {
		return err
	}
	if _, err := os.Stat(configPath); os.IsNotExist(err) {
		return runSetupWizard(configPath)
	}
	if fileDropRunning() {
		openBrowser("http://127.0.0.1:7066")
		return nil
	}
	cfg, err := configFromSaved(configPath)
	if err != nil {
		return err
	}
	return runService(cfg)
}

func fileDropRunning() bool {
	client := &http.Client{Timeout: 700 * time.Millisecond}
	response, err := client.Get("http://127.0.0.1:7066/api/auth/status")
	if err != nil {
		return false
	}
	defer response.Body.Close()
	return response.StatusCode == http.StatusOK
}

func configFromSaved(path string) (Config, error) {
	cfg := loadConfig()
	raw, err := os.ReadFile(path)
	if err != nil {
		return cfg, err
	}
	var saved savedConfig
	if err := json.Unmarshal(raw, &saved); err != nil {
		return cfg, fmt.Errorf("配置文件损坏：%w", err)
	}
	if saved.Role != "host" && saved.Role != "signal" {
		return cfg, errors.New("配置文件中的角色无效")
	}
	base, err := executableDir()
	if err != nil {
		return cfg, err
	}
	cfg.Mode = saved.Role
	cfg.SignalURL = strings.TrimRight(saved.SignalURL, "/")
	cfg.PublicIP = saved.PublicIP
	if saved.Role == "host" && saved.StorageDir != "" {
		cfg.StorageDir = saved.StorageDir
	} else {
		cfg.StorageDir = storageDirForMode(base, saved.Role)
	}
	cfg.Tray = true
	cfg.ConfigFile = path
	cfg.RuntimeDir = runtimeDirForMode(base, saved.Role)
	cfg.LogFile = filepath.Join(cfg.RuntimeDir, ".logs", "filedrop.log")
	cfg.HostName = saved.HostName
	cfg.ConnectSalt = saved.ConnectSalt
	cfg.ConnectHash = saved.ConnectHash
	cfg.ConnectIterations = saved.ConnectIterations
	cfg.HostAccessKey = saved.HostAccessKey
	cfg.HostToken = saved.HostToken
	if saved.Role == "host" {
		cfg.RoomID = saved.RoomID
	} else if cfg.HostAccessKey == "" {
		cfg.HostAccessKey, err = newHostAccessKey()
		if err != nil {
			return cfg, err
		}
		saved.HostAccessKey = cfg.HostAccessKey
		if err := saveConfig(path, saved); err != nil {
			return cfg, fmt.Errorf("生成 A 接入 Key 后保存配置失败：%w", err)
		}
	}
	if saved.Role == "host" && saved.EncryptedSignalPassword != "" {
		cfg.SignalPassword, err = unprotectSecret(saved.EncryptedSignalPassword, cfg.RuntimeDir)
		if err != nil {
			return cfg, fmt.Errorf("无法解密 C 登录凭据：%w", err)
		}
	}
	return cfg, nil
}

func saveConfig(path string, saved savedConfig) error {
	saved.Version = 1
	return writeJSONAtomic(path, saved)
}

func normalizeURL(value string) string {
	value = strings.TrimSpace(value)
	if value != "" && !strings.HasPrefix(value, "http://") && !strings.HasPrefix(value, "https://") {
		value = "http://" + value
	}
	return strings.TrimRight(value, "/")
}

type setupRequest struct {
	Role            string `json:"role"`
	Password        string `json:"password"`
	SignalURL       string `json:"signalUrl"`
	PublicIP        string `json:"publicIp"`
	EnableTURN      bool   `json:"enableTurn"`
	StorageDir      string `json:"storageDir"`
	HostName        string `json:"hostName"`
	ConnectPassword string `json:"connectPassword"`
	HostAccessKey   string `json:"hostAccessKey"`
}

func runSetupWizard(configPath string) error {
	listener, err := net.Listen("tcp", "127.0.0.1:7066")
	if err != nil {
		return fmt.Errorf("端口 7066 已被占用：%w", err)
	}
	base := filepath.Dir(configPath)
	var once sync.Once
	launchDone := make(chan error, 1)
	var setupServer *http.Server
	var heartbeatMu sync.Mutex
	var lastHeartbeat time.Time
	var abandonedAt time.Time
	startedAt := time.Now()
	setupFinished := make(chan struct{})
	var finishOnce sync.Once

	mux := http.NewServeMux()
	mux.HandleFunc("GET /", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/" && r.URL.Path != "/setup" {
			http.NotFound(w, r)
			return
		}
		data, err := webui.Files.ReadFile("setup.html")
		if err != nil {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		_, _ = w.Write(data)
	})
	mux.HandleFunc("GET /setup.js", func(w http.ResponseWriter, r *http.Request) {
		data, _ := webui.Files.ReadFile("setup.js")
		w.Header().Set("Content-Type", "text/javascript; charset=utf-8")
		_, _ = w.Write(data)
	})
	mux.HandleFunc("GET /styles.css", func(w http.ResponseWriter, r *http.Request) {
		data, _ := webui.Files.ReadFile("styles.css")
		w.Header().Set("Content-Type", "text/css; charset=utf-8")
		_, _ = w.Write(data)
	})
	mux.HandleFunc("GET /favicon.ico", func(w http.ResponseWriter, r *http.Request) {
		data, _ := webui.Files.ReadFile("favicon.ico")
		w.Header().Set("Content-Type", "image/x-icon")
		_, _ = w.Write(data)
	})
	mux.HandleFunc("POST /api/setup/heartbeat", func(w http.ResponseWriter, r *http.Request) {
		heartbeatMu.Lock()
		lastHeartbeat = time.Now()
		abandonedAt = time.Time{}
		heartbeatMu.Unlock()
		w.WriteHeader(http.StatusNoContent)
	})
	mux.HandleFunc("POST /api/setup/abandon", func(w http.ResponseWriter, r *http.Request) {
		heartbeatMu.Lock()
		abandonedAt = time.Now()
		heartbeatMu.Unlock()
		w.WriteHeader(http.StatusNoContent)
	})
	mux.HandleFunc("POST /api/setup", func(w http.ResponseWriter, r *http.Request) {
		var req setupRequest
		defer r.Body.Close()
		if err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&req); err != nil {
			writeError(w, http.StatusBadRequest, "配置内容格式不正确")
			return
		}
		if req.Role != "host" && req.Role != "signal" {
			writeError(w, http.StatusBadRequest, "请选择 A 主机或 C 信令端")
			return
		}
		storage, err := resolvedSetupStorage(base, req.Role, req.StorageDir)
		if err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		if err := os.MkdirAll(storage, 0o750); err != nil {
			writeError(w, http.StatusInternalServerError, "无法创建数据目录")
			return
		}
		runtimeDir := runtimeDirForMode(base, req.Role)
		if err := os.MkdirAll(runtimeDir, 0o750); err != nil {
			writeError(w, http.StatusInternalServerError, "无法创建运行状态目录")
			return
		}
		if req.Role == "signal" {
			req.Password = strings.TrimSpace(req.Password)
			if len([]rune(req.Password)) < authPasswordMin {
				writeError(w, http.StatusBadRequest, "C 登录密码至少需要 8 位")
				return
			}
			auth, err := NewAuthManager(runtimeDir, req.Password)
			if err != nil {
				writeError(w, http.StatusInternalServerError, err.Error())
				return
			}
			if !auth.Authenticate(req.Password) {
				authPath := filepath.Join(runtimeDir, ".auth.json")
				writeJSON(w, http.StatusConflict, map[string]any{
					"error":    "C 运行目录已经设置过另一个密码。",
					"code":     "auth_exists",
					"authPath": authPath,
				})
				return
			}
		}

		saved := savedConfig{Role: req.Role, Version: 1}
		if req.Role == "signal" {
			if strings.TrimSpace(req.PublicIP) != "" {
				if net.ParseIP(req.PublicIP) == nil {
					writeError(w, http.StatusBadRequest, "C 公网 IPv4 格式不正确")
					return
				}
				saved.PublicIP = strings.TrimSpace(req.PublicIP)
			}
			if req.EnableTURN && saved.PublicIP == "" {
				writeError(w, http.StatusBadRequest, "启用 TURN 时必须填写 C 公网 IPv4")
				return
			}
			saved.HostAccessKey, err = newHostAccessKey()
			if err != nil {
				writeError(w, http.StatusInternalServerError, "无法生成 A 接入 Key")
				return
			}
		} else {
			saved.StorageDir = storage
			signalURL, accessKey := parseHostAccessInput(req.SignalURL, req.HostAccessKey)
			saved.SignalURL = signalURL
			if signalURL == "" {
				writeError(w, http.StatusBadRequest, "A 主机必须填写 C 的信令地址")
				return
			}
			if accessKey == "" {
				writeError(w, http.StatusBadRequest, "请填写 C 提供的 A 接入 Key")
				return
			}
			enrollment, err := enrollHost(signalURL, accessKey, strings.TrimSpace(req.HostName))
			if err != nil {
				writeError(w, http.StatusBadRequest, err.Error())
				return
			}
			if len([]rune(req.ConnectPassword)) < authPasswordMin {
				writeError(w, http.StatusBadRequest, "连接密码至少需要 8 位")
				return
			}
			salt := make([]byte, authSaltBytes)
			if _, err := rand.Read(salt); err != nil {
				writeError(w, http.StatusInternalServerError, "无法生成连接密码凭据")
				return
			}
			saved.HostName = strings.TrimSpace(req.HostName)
			if saved.HostName == "" {
				saved.HostName = enrollment.HostName
			}
			saved.HostToken = enrollment.HostToken
			saved.RoomID = enrollment.RoomID
			saved.ConnectSalt = salt
			saved.ConnectIterations = authIterations
			saved.ConnectHash = pbkdf2.Key(
				[]byte(req.ConnectPassword), salt, authIterations, authHashBytes, sha256.New)
		}
		if err := saveConfig(configPath, saved); err != nil {
			writeError(w, http.StatusInternalServerError, "无法保存配置文件")
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"ok":      true,
			"message": "配置完成，FileDrop 将进入后台运行。",
		})
		finishOnce.Do(func() { close(setupFinished) })
		once.Do(func() {
			go func() {
				time.Sleep(400 * time.Millisecond)
				_ = setupServer.Close()
				time.Sleep(100 * time.Millisecond)
				launchErr := launchService(configPath)
				if launchErr != nil {
					showErrorDialog("启动 FileDrop 失败：" + launchErr.Error())
				}
				launchDone <- launchErr
			}()
		})
	})
	mux.HandleFunc("GET /api/setup/browse", handleSetupBrowse)
	mux.HandleFunc("POST /api/setup/mkdir", handleSetupMkdir)
	mux.HandleFunc("POST /api/setup/reset-auth", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Role       string `json:"role"`
			StorageDir string `json:"storageDir"`
		}
		defer r.Body.Close()
		if err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&req); err != nil {
			writeError(w, http.StatusBadRequest, "重置请求格式不正确")
			return
		}
		if _, err := resolvedSetupStorage(base, req.Role, req.StorageDir); err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		runtimeDir := runtimeDirForMode(base, req.Role)
		authPath := filepath.Join(runtimeDir, ".auth.json")
		if err := os.Remove(authPath); err != nil && !os.IsNotExist(err) {
			writeError(w, http.StatusInternalServerError, "无法清除旧密码文件")
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"ok": true, "message": "旧密码已清除，请再次点击“完成配置并启动”。",
		})
	})

	setupServer = &http.Server{Handler: mux, ReadHeaderTimeout: 10 * time.Second}
	go func() {
		ticker := time.NewTicker(5 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-setupFinished:
				return
			case <-ticker.C:
				heartbeatMu.Lock()
				last := lastHeartbeat
				abandoned := abandonedAt
				heartbeatMu.Unlock()
				now := time.Now()
				if (last.IsZero() && now.Sub(startedAt) > 2*time.Minute) ||
					(!abandoned.IsZero() && now.Sub(abandoned) > 5*time.Second &&
						(last.IsZero() || !last.After(abandoned))) ||
					(!last.IsZero() && now.Sub(last) > 90*time.Second) {
					_ = setupServer.Close()
					return
				}
			}
		}
	}()
	log.Printf("首次配置地址：http://127.0.0.1:7066/")
	openBrowser("http://127.0.0.1:7066/")
	err = setupServer.Serve(listener)
	if errors.Is(err, http.ErrServerClosed) {
		select {
		case launchErr := <-launchDone:
			return launchErr
		case <-time.After(3 * time.Second):
			return nil
		}
	}
	if err == nil {
		return nil
	}
	return err
}

func resolvedSetupStorage(base, role, requested string) (string, error) {
	storage := storageDirForMode(base, role)
	if role == "signal" {
		return storage, nil
	}
	if role != "host" {
		return "", errors.New("请选择有效角色")
	}
	storage = strings.TrimSpace(requested)
	if storage == "" {
		storage = filepath.Join(base, "data")
	} else if !filepath.IsAbs(storage) {
		storage = filepath.Join(base, storage)
	}
	storage = filepath.Clean(storage)
	if samePath(storage, filepath.VolumeName(storage)+string(filepath.Separator)) {
		return "", errors.New("不能直接使用磁盘根目录")
	}
	return storage, nil
}

func samePath(left, right string) bool {
	left = strings.TrimRight(strings.ToLower(filepath.Clean(left)), `\/`)
	right = strings.TrimRight(strings.ToLower(filepath.Clean(right)), `\/`)
	return left == right
}

func verifySignalPassword(signalURL, password string) error {
	client := &http.Client{Timeout: 10 * time.Second}
	raw, _ := json.Marshal(map[string]string{"password": password})
	response, err := client.Post(signalURL+"/api/login", "application/json", bytes.NewReader(raw))
	if err != nil {
		return fmt.Errorf("无法连接 C（%s）：%w", signalURL, err)
	}
	defer response.Body.Close()
	switch response.StatusCode {
	case http.StatusOK:
		return nil
	case http.StatusUnauthorized:
		return errors.New("C 登录失败（401）：A 输入的访问密码与 C 当前密码不一致")
	case http.StatusTooManyRequests:
		return errors.New("C 登录失败（429）：密码错误次数过多，已暂时锁定，请等待约 30 秒或在 C 端重新配置")
	case http.StatusNotFound:
		return errors.New("C 登录失败（404）：该地址不是可用的 FileDrop 信令端，请检查端口是否为 7066")
	default:
		return fmt.Errorf("C 登录失败（HTTP %d），请检查 C 的运行日志", response.StatusCode)
	}
}
