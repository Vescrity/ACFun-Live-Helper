package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"mime"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"aclivehelper/backend"
)

type App struct {
	profile       profile
	stateMu       sync.Mutex
	ctx           context.Context
	cancel        context.CancelFunc
	backendServer *backend.Server
	backendURL    string
	overlayServer *http.Server
	overlayURL    string
	overlayError  error
	overlayCancel context.CancelFunc
	overlay       overlayFeed
	logFile       *os.File
	logPath       string
	logMu         sync.Mutex
	logClosed     bool
	sysStatsMu    sync.Mutex
	cpuPercent    float64
	memPercent    float64
	stopStatsChan chan struct{}
	isMini        bool
	miniMu        sync.Mutex
	miniProcess   *exec.Cmd
	miniClosing   bool
}

func NewApp(selectedProfile profile, isMini bool) *App {
	ctx, cancel := context.WithCancel(context.Background())
	return &App{
		profile:       selectedProfile,
		ctx:           ctx,
		cancel:        cancel,
		isMini:        isMini,
		stopStatsChan: make(chan struct{}),
	}
}

func (a *App) GetProfileName() string {
	return a.profile.name
}

// ========== 共享业务逻辑：日志 ==========

func (a *App) setupLogFile() error {
	a.logMu.Lock()
	defer a.logMu.Unlock()

	if a.logClosed {
		return errors.New("日志文件已关闭")
	}
	if a.logFile != nil {
		return nil
	}

	logDir := filepath.Join(a.profile.dir, "logs")
	if err := os.MkdirAll(logDir, 0o700); err != nil {
		return err
	}
	name := "app.log"
	if a.isMini {
		name = "mini.log"
	}
	path := filepath.Join(logDir, name)
	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	a.logFile = f
	a.logPath = path
	log.SetOutput(io.MultiWriter(f, os.Stderr))
	log.SetFlags(log.LstdFlags | log.Lmicroseconds)
	return nil
}

func (a *App) closeLogFile() {
	a.logMu.Lock()
	defer a.logMu.Unlock()
	a.logClosed = true
	if a.logFile != nil {
		log.SetOutput(os.Stderr)
		_ = a.logFile.Close()
		a.logFile = nil
	}
}

// GetLogPath 返回日志文件绝对路径。
func (a *App) GetLogPath() (string, error) {
	if err := a.setupLogFile(); err != nil {
		return "", err
	}
	a.logMu.Lock()
	defer a.logMu.Unlock()
	if a.logFile == nil {
		return "", errors.New("日志文件已关闭")
	}
	return a.logPath, nil
}

// AppendLog 写一行前端日志到同一个日志文件。
func (a *App) AppendLog(message string) error {
	text := strings.TrimSpace(message)
	if text == "" {
		return nil
	}
	if err := a.setupLogFile(); err != nil {
		return err
	}
	a.logMu.Lock()
	defer a.logMu.Unlock()
	if a.logFile == nil {
		return errors.New("日志文件已关闭")
	}
	text = strings.NewReplacer("\r", " ", "\n", " ").Replace(text)
	_, err := fmt.Fprintf(a.logFile, "%s [frontend] %s\n", time.Now().Format("2006/01/02 15:04:05.000000"), text)
	return err
}

// OpenLogFolder 在文件管理器中打开日志文件夹。
func (a *App) OpenLogFolder() error {
	path, err := a.GetLogPath()
	if err != nil {
		return err
	}
	folder := filepath.Dir(path)
	switch runtime.GOOS {
	case "windows":
		return startDesktopProcess(exec.Command("explorer", folder))
	case "darwin":
		return startDesktopProcess(exec.Command("open", folder))
	default:
		return startDesktopProcess(exec.Command("xdg-open", folder))
	}
}

func startDesktopProcess(cmd *exec.Cmd) error {
	if err := cmd.Start(); err != nil {
		return err
	}
	go func() { _ = cmd.Wait() }()
	return nil
}

func (a *App) GetBackendURL() string {
	return a.backendURL
}

func (a *App) startBackend() error {
	credentialPath := filepath.Join(a.profile.dir, "acfun-session.json")
	server, err := backend.Start(backend.Options{
		Debug:   true,
		TCP:     envBool("ACLIVE_BACKEND_TCP"),
		LogAll:  envBool("ACLIVE_BACKEND_LOGALL"),
		OnDanmu: a.overlay.publishDanmu,
		LoadCredential: func() ([]byte, error) {
			data, err := os.ReadFile(credentialPath)
			if errors.Is(err, os.ErrNotExist) {
				return nil, nil
			}
			return data, err
		},
		SaveCredential: func(data []byte) error {
			if len(data) != 0 {
				return replaceProfileFile(credentialPath, data)
			}
			if err := os.Remove(credentialPath); !errors.Is(err, os.ErrNotExist) {
				return err
			}
			return nil
		},
		LoadOBSSettings:   a.loadOBSSettings,
		SaveOBSConnection: a.saveOBSConnection,
		OverlayURL:        a.GetOverlayBaseUrl,
		LoadLiveJournal:   a.loadLiveJournal,
		SaveLiveJournal:   a.saveLiveJournal,
		PrepareCover:      a.prepareCover,
	})
	if err != nil {
		return err
	}
	a.backendServer = server
	a.backendURL = server.URL()
	return nil
}

func (a *App) restoreOBS() {
	ctx, server := a.ctx, a.backendServer
	go func() {
		if err := server.RestoreOBS(ctx); err != nil && !errors.Is(err, context.Canceled) {
			log.Printf("恢复 OBS 连接失败: %v", err)
		}
	}()
}

func (a *App) stopBackend() {
	if a.backendServer != nil {
		if err := a.backendServer.Close(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Printf("failed to close embedded backend: %v", err)
		}
	}
}

// ========== 共享业务逻辑：系统信息 ==========

type SystemStatsResult struct {
	CPU    float64 `json:"cpu"`
	Memory float64 `json:"memory"`
}

func (a *App) GetSystemStats() SystemStatsResult {
	a.sysStatsMu.Lock()
	defer a.sysStatsMu.Unlock()
	return SystemStatsResult{
		CPU:    a.cpuPercent,
		Memory: a.memPercent,
	}
}

func (a *App) GetNetworkDelay() int {
	start := time.Now()
	conn, err := net.DialTimeout("tcp", "live.acfun.cn:443", 1500*time.Millisecond)
	if err != nil {
		conn, err = net.DialTimeout("tcp", "www.acfun.cn:80", 1500*time.Millisecond)
		if err != nil {
			return -1
		}
	}
	defer conn.Close()
	return int(time.Since(start).Milliseconds())
}

func (a *App) trackSystemStats() {
	ticker := time.NewTicker(2 * time.Second)
	defer ticker.Stop()

	state := newSysStatsState()

	for {
		select {
		case <-a.stopStatsChan:
			return
		case <-ticker.C:
			cpu, mem := state.collect()
			a.sysStatsMu.Lock()
			a.cpuPercent = cpu
			a.memPercent = mem
			a.sysStatsMu.Unlock()
		}
	}
}

func (a *App) GetSystemFonts() []string {
	return getPlatformFonts()
}

// ========== 工具函数 ==========

func contentType(assetPath string) string {
	mimeType := mime.TypeByExtension(filepath.Ext(assetPath))
	if mimeType != "" {
		return mimeType
	}
	return "application/octet-stream"
}

func envBool(name string) bool {
	value := strings.ToLower(strings.TrimSpace(os.Getenv(name)))
	return value == "1" || value == "true" || value == "yes"
}
