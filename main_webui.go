//go:build !wails

package main

import (
	"context"
	"flag"
	"fmt"
	"log"
	"net"
	"net/http"
	"os/exec"
	"os/signal"
	"runtime"
	"strconv"
	"syscall"
	"time"
)

func main() {
	port := flag.Int("port", 15369, "HTTP server port")
	profileName := flag.String("profile", defaultProfileName, "configuration profile")
	flag.Parse()

	selectedProfile, err := openProfile(*profileName)
	if err != nil {
		log.Fatal(err)
	}
	lock, err := selectedProfile.lock()
	if err != nil {
		log.Fatal(err)
	}
	defer lock.Close()
	app := NewApp(selectedProfile, false)

	if err := app.setupLogFile(); err != nil {
		log.Printf("failed to setup log file: %v", err)
	}
	defer app.closeLogFile()
	log.Printf("==== ACFun Live Helper (WebUI) started; os=%s arch=%s ====", runtime.GOOS, runtime.GOARCH)

	if err := app.startBackend(); err != nil {
		log.Fatalf("无法启动内嵌后端: %v", err)
	}
	defer app.stopBackend()
	if err := app.startOverlayServer(); err != nil {
		log.Printf("failed to start danmaku overlay server: %v", err)
	}
	app.restoreOBS()
	defer app.stopOverlayServer(context.Background())

	go app.trackSystemStats()
	defer close(app.stopStatsChan)
	defer app.cancel()

	// HTTP 服务：前端静态文件 + API
	listener, err := net.Listen("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(*port)))
	if err != nil {
		log.Printf("port %d unavailable, fallback to random: %v", *port, err)
		listener, err = net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			log.Fatal(err)
		}
	}

	mux := http.NewServeMux()
	closePlayback := registerWebUIHandlers(mux, app)
	defer closePlayback()

	// /mini 路由：模拟 mini 悬浮窗模式，让前端 isMiniMode 返回 true
	mux.HandleFunc("/mini", func(w http.ResponseWriter, r *http.Request) {
		data, err := embeddedAssets.ReadFile("dist/index.html")
		if err != nil {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Write(data)
	})

	// Serve embedded dist/ frontend (built via npm run build, embedded at compile time).
	// No runtime dependency on disk directories.
	mux.Handle("/", http.FileServer(http.FS(frontendFS)))

	addr := listener.Addr().String()
	server := &http.Server{
		Handler:           mux,
		ReadHeaderTimeout: 10 * time.Second,
	}

	log.Printf("WebUI started at http://%s", addr)
	openBrowser(fmt.Sprintf("http://%s", addr))

	signalCtx, stopSignals := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stopSignals()
	serveDone := make(chan error, 1)
	go func() {
		serveDone <- server.Serve(listener)
	}()
	select {
	case err := <-serveDone:
		if err != http.ErrServerClosed {
			log.Printf("WebUI stopped: %v", err)
		}
	case <-signalCtx.Done():
		shutdownCtx, shutdownCancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer shutdownCancel()
		if err := server.Shutdown(shutdownCtx); err != nil {
			_ = server.Close()
		}
	}
}

func openBrowser(url string) {
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "windows":
		cmd = exec.Command("cmd", "/c", "start", url)
	case "darwin":
		cmd = exec.Command("open", url)
	default:
		// Linux: try xdg-open, then sensible-browser, then www-browser
		cmd = exec.Command("xdg-open", url)
	}
	if err := cmd.Start(); err != nil {
		log.Printf("failed to open browser: %v; please open %s manually", err, url)
	}
}
