//go:build wails

package main

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net/url"
	"os"
	"os/exec"
	"runtime"
	"strconv"
	"strings"
	"time"

	wailsRuntime "github.com/wailsapp/wails/v2/pkg/runtime"
)

// ========== Wails 生命周期 ==========

func (a *App) startup(ctx context.Context) {
	a.ctx = ctx
	a.cancel = func() {} // Wails manages lifecycle

	if err := a.setupLogFile(); err != nil {
		log.Printf("failed to setup log file: %v", err)
	}
	log.Printf("==== ACFun Live Helper started; os=%s arch=%s ====", runtime.GOOS, runtime.GOARCH)
	if !a.isMini {
		if err := a.startOverlayServer(); err != nil {
			log.Printf("failed to start danmaku overlay server: %v", err)
		}
		a.restoreOBS()
	}

	go a.trackSystemStats()

	// 仅悬浮 mini 进程注册全局热键（默认 Ctrl+Alt+Shift+G），用于切换鼠标穿透模式。
	if a.isMini {
		startGlobalHotkey(uintptr(modCtrl|modAlt|modShift), uintptr(vkG), func() {
			wailsRuntime.EventsEmit(a.ctx, "mini:click-through-toggle")
		})
	}
}

func (a *App) shutdown(ctx context.Context) {
	if a.stopStatsChan != nil {
		close(a.stopStatsChan)
	}
	a.closeMiniWindow()
	a.stopOverlayServer(ctx)
	a.closeLogFile()
}

// ========== Wails UI 操作 ==========

func (a *App) CopyText(text string) error {
	if a.ctx == nil {
		return errors.New("application is not ready")
	}
	return wailsRuntime.ClipboardSetText(a.ctx, text)
}

func (a *App) OpenExternalURL(rawURL string) error {
	if a.ctx == nil {
		return errors.New("application is not ready")
	}
	target, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil || target.Hostname() == "" || target.User != nil || (target.Scheme != "http" && target.Scheme != "https") {
		return errors.New("只支持打开有效的 HTTP(S) 地址")
	}
	wailsRuntime.BrowserOpenURL(a.ctx, target.String())
	return nil
}

func (a *App) SetAlwaysOnTop(enabled bool) {
	wailsRuntime.WindowSetAlwaysOnTop(a.ctx, enabled)
}

func (a *App) SetWindowSize(width, height int) {
	wailsRuntime.WindowSetSize(a.ctx, width, height)
}

func (a *App) IsMiniMode() bool {
	return a.isMini
}

// ========== Wails 文件选择框 ==========

func (a *App) OpenCoverFile() (string, error) {
	if a.ctx == nil || a.isMini {
		return "", errors.New("请从主窗口选择封面")
	}

	path, err := wailsRuntime.OpenFileDialog(a.ctx, wailsRuntime.OpenDialogOptions{
		Title: "选择直播封面",
		Filters: []wailsRuntime.FileFilter{
			{
				DisplayName: "图片文件 (*.jpg;*.jpeg;*.png;*.webp;*.gif)",
				Pattern:     "*.jpg;*.jpeg;*.png;*.webp;*.gif",
			},
		},
	})
	if err != nil || path == "" {
		return "", err
	}
	return a.importSelectedCover(path)
}

// ========== Wails 录播下载（弹出保存对话框） ==========

func (a *App) DownloadPlaybackToFile(userID, liveID, suggestedName string) (string, error) {
	download, err := a.openPlayback(a.ctx, userID, liveID, suggestedName)
	if err != nil {
		return "", err
	}
	defer download.Close()
	savePath, err := wailsRuntime.SaveFileDialog(a.ctx, wailsRuntime.SaveDialogOptions{
		Title:           "保存录播",
		DefaultFilename: download.name,
		Filters: []wailsRuntime.FileFilter{
			{DisplayName: "视频文件 (*.ts;*.mp4;*.flv)", Pattern: "*.ts;*.mp4;*.flv"},
			{DisplayName: "所有文件 (*.*)", Pattern: "*.*"},
		},
	})
	if err != nil || savePath == "" {
		return "", err
	}
	if err := download.saveAs(a.ctx, savePath); err != nil {
		return "", err
	}
	return savePath, nil
}

// ========== Wails Mini 窗口管理 ==========

func (a *App) closeMiniWindow() {
	a.miniMu.Lock()
	a.miniClosing = true
	cmd := a.miniProcess
	a.miniMu.Unlock()
	if cmd != nil {
		if err := cmd.Process.Kill(); err != nil && !errors.Is(err, os.ErrProcessDone) {
			log.Printf("[Wails] failed to close mini window process: %v", err)
		}
	}
}

func (a *App) LaunchMiniWindow() error {
	a.miniMu.Lock()
	defer a.miniMu.Unlock()
	if a.isMini || a.backendServer == nil || a.miniClosing {
		return errors.New("悬浮窗只能从运行中的主窗口打开")
	}
	if a.miniProcess != nil {
		return nil
	}

	exe, err := os.Executable()
	if err != nil {
		return err
	}

	token := fmt.Sprintf("%d-%d", os.Getpid(), time.Now().UnixNano())
	tokenFile, err := os.CreateTemp("", "aclive-mini-*.token")
	if err != nil {
		return err
	}
	if _, err := tokenFile.WriteString(token); err != nil {
		_ = tokenFile.Close()
		_ = os.Remove(tokenFile.Name())
		return err
	}
	if err := tokenFile.Close(); err != nil {
		_ = os.Remove(tokenFile.Name())
		return err
	}

	cmd := exec.Command(exe, "--profile", a.profile.name)
	cmd.Env = append(os.Environ(),
		"ACLIVE_MINI_WINDOW=1",
		"ACLIVE_MINI_TOKEN="+token,
		"ACLIVE_MINI_TOKEN_FILE="+tokenFile.Name(),
		"ACLIVE_PARENT_PID="+strconv.Itoa(os.Getpid()),
		"ACLIVE_PARENT_BACKEND_URL="+a.backendServer.MiniURL(),
	)
	if err := cmd.Start(); err != nil {
		_ = os.Remove(tokenFile.Name())
		return err
	}

	a.miniProcess = cmd

	go func() {
		_ = cmd.Wait()
		_ = os.Remove(tokenFile.Name())
		a.miniMu.Lock()
		a.miniProcess = nil
		a.miniMu.Unlock()
	}()

	return nil
}

// ========== Wails 鼠标穿透 & 全局热键 ==========

func (a *App) SetMouseClickThrough(enable bool) error {
	if !a.isMini {
		return nil
	}
	hwnd := findOwnVisibleHWND()
	if hwnd == 0 {
		return errors.New("mini window handle not found")
	}
	return applyMouseClickThrough(hwnd, enable)
}

func (a *App) SetMouseClickThroughHotkey(mods uint32, vk uint32) error {
	if !a.isMini {
		return nil
	}
	if vk == 0 {
		return errors.New("invalid virtual key code")
	}
	return updateGlobalHotkey(uintptr(mods), uintptr(vk))
}
