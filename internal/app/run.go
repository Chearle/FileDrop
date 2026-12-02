package app

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
)

type Config struct {
	ListenAddr         string
	StorageDir         string
	RuntimeDir         string
	ChunkSize          int64
	MaxUpload          int64
	Mode               string
	SignalURL          string
	RoomID             string
	TLSCert            string
	TLSKey             string
	STUNURLs           []string
	PublicIP           string
	TurnPort           int
	TurnMin            int
	TurnMax            int
	AccessPassword     string
	SignalPassword     string
	DisableAuthForTest bool
	Tray               bool
	LogFile            string
	ConfigFile         string
	HostName           string
	ConnectSalt        []byte
	ConnectHash        []byte
	ConnectIterations  int
	HostAccessKey      string
	HostToken          string
}

func loadConfig() Config {
	cfg := Config{
		ListenAddr:     getenv("LISTEN_ADDR", ":7066"),
		StorageDir:     getenv("STORAGE_DIR", "data"),
		ChunkSize:      getenvInt64("CHUNK_SIZE", 8<<20),
		MaxUpload:      getenvInt64("MAX_UPLOAD_BYTES", 1<<40),
		Mode:           strings.ToLower(getenv("MODE", "local")),
		SignalURL:      strings.TrimRight(getenv("SIGNAL_URL", ""), "/"),
		RoomID:         getenv("ROOM_ID", ""),
		TLSCert:        getenv("TLS_CERT", ""),
		TLSKey:         getenv("TLS_KEY", ""),
		PublicIP:       getenv("PUBLIC_IP", ""),
		TurnPort:       int(getenvInt64("TURN_PORT", 3478)),
		TurnMin:        int(getenvInt64("TURN_RELAY_MIN_PORT", 50000)),
		TurnMax:        int(getenvInt64("TURN_RELAY_MAX_PORT", 50100)),
		AccessPassword: getenv("ACCESS_PASSWORD", ""),
		SignalPassword: getenv("SIGNAL_PASSWORD", ""),
		LogFile:        getenv("LOG_FILE", ""),
	}
	cfg.HostName = getenv("HOST_NAME", "")
	for _, value := range strings.Split(getenv("STUN_URLS", "stun:stun.cloudflare.com:3478,stun:stun.l.google.com:19302"), ",") {
		if value = strings.TrimSpace(value); value != "" {
			cfg.STUNURLs = append(cfg.STUNURLs, value)
		}
	}
	return cfg
}

func parseFlags(cfg Config) Config {
	flag.StringVar(&cfg.ListenAddr, "listen", cfg.ListenAddr, "HTTP listen address")
	flag.StringVar(&cfg.StorageDir, "storage", cfg.StorageDir, "file storage directory")
	flag.StringVar(&cfg.Mode, "mode", cfg.Mode, "local, host, or signal")
	flag.StringVar(&cfg.SignalURL, "signal", cfg.SignalURL, "public signaling server URL")
	flag.StringVar(&cfg.RoomID, "room", cfg.RoomID, "persistent room identifier")
	flag.StringVar(&cfg.TLSCert, "tls-cert", cfg.TLSCert, "TLS certificate file")
	flag.StringVar(&cfg.TLSKey, "tls-key", cfg.TLSKey, "TLS private key file")
	flag.BoolVar(&cfg.Tray, "tray", cfg.Tray, "run in the Windows notification area")
	flag.StringVar(&cfg.LogFile, "log-file", cfg.LogFile, "write logs to this file")
	flag.StringVar(&cfg.ConfigFile, "config", cfg.ConfigFile, "load a saved single-file configuration")
	flag.Parse()
	cfg.Mode = strings.ToLower(cfg.Mode)
	cfg.SignalURL = strings.TrimRight(cfg.SignalURL, "/")
	return cfg
}

func getenv(key, fallback string) string {
	if value := os.Getenv(key); value != "" {
		return value
	}
	return fallback
}

func getenvInt64(key string, fallback int64) int64 {
	raw := os.Getenv(key)
	if raw == "" {
		return fallback
	}
	value, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || value <= 0 {
		log.Printf("invalid %s=%q; using %d", key, raw, fallback)
		return fallback
	}
	return value
}

func Main() {
	if len(os.Args) == 1 {
		if err := runDefaultLauncher(); err != nil {
			showErrorDialog(err.Error())
		}
		return
	}
	cfg := parseFlags(loadConfig())
	if cfg.ConfigFile != "" {
		savedConfiguration, err := configFromSaved(cfg.ConfigFile)
		if err != nil {
			showErrorDialog(err.Error())
			return
		}
		cfg = savedConfiguration
	}
	if err := runService(cfg); err != nil {
		showErrorDialog(err.Error())
	}
}

func runService(cfg Config) error {
	if cfg.Mode == "host" || cfg.Mode == "signal" {
		executable, err := os.Executable()
		if err != nil {
			return fmt.Errorf("无法确定程序目录：%w", err)
		}
		folder := "data"
		if cfg.Mode == "signal" {
			folder = "data-signal"
		}
		if cfg.Mode == "signal" || cfg.StorageDir == "" || cfg.StorageDir == "data" {
			cfg.StorageDir = filepath.Join(filepath.Dir(executable), folder)
		} else if !filepath.IsAbs(cfg.StorageDir) {
			cfg.StorageDir = filepath.Join(filepath.Dir(executable), cfg.StorageDir)
		}
		cfg.RuntimeDir = runtimeDirForMode(filepath.Dir(executable), cfg.Mode)
	}
	app, err := NewServer(cfg)
	if err != nil {
		return err
	}

	httpServer := &http.Server{
		Addr:              cfg.ListenAddr,
		Handler:           app.Handler(),
		ReadHeaderTimeout: 15 * time.Second,
		IdleTimeout:       2 * time.Minute,
	}

	if cfg.LogFile != "" {
		if err := os.MkdirAll(filepath.Dir(cfg.LogFile), 0o750); err == nil {
			if logFile, openErr := os.OpenFile(cfg.LogFile, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600); openErr == nil {
				log.SetOutput(io.MultiWriter(os.Stdout, logFile))
			}
		}
	}

	stop := make(chan os.Signal, 1)
	signal.Notify(stop, os.Interrupt, syscall.SIGTERM)
	app.Start()
	go func() {
		<-stop
		app.Close()
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if err := httpServer.Shutdown(ctx); err != nil {
			log.Printf("停止服务器失败：%v", err)
		}
	}()

	log.Printf("FileDrop 正在运行 | 模式：%s | 监听地址：%s | 存储目录：%s | 单文件上限：%s",
		cfg.Mode, cfg.ListenAddr, app.StorageDir(), formatBytes(cfg.MaxUpload))
	if cfg.Mode == "host" {
		if joinURL := app.JoinURL(); joinURL != "" {
			log.Printf("B 异网客户端访问链接：%s", joinURL)
		}
	}
	serve := func() error {
		if cfg.TLSCert != "" || cfg.TLSKey != "" {
			if cfg.TLSCert == "" || cfg.TLSKey == "" {
				return errors.New("TLS_CERT 和 TLS_KEY 必须同时设置")
			}
			return httpServer.ListenAndServeTLS(cfg.TLSCert, cfg.TLSKey)
		}
		return httpServer.ListenAndServe()
	}
	if cfg.Tray {
		serveErrors := make(chan error, 1)
		go func() {
			serveErrors <- serve()
		}()
		runTray(httpServer, app, cfg, serveErrors)
		return nil
	}
	serveErr := serve()
	if serveErr != nil && !errors.Is(serveErr, http.ErrServerClosed) {
		return serveErr
	}
	return nil
}

func formatBytes(value int64) string {
	const unit = 1024
	if value < unit {
		return strconv.FormatInt(value, 10) + " B"
	}
	div, exp := int64(unit), 0
	for n := value / unit; n >= unit; n /= unit {
		div *= unit
		exp++
	}
	return strconv.FormatFloat(float64(value)/float64(div), 'f', 1, 64) + " " + []string{"KiB", "MiB", "GiB", "TiB"}[exp]
}
