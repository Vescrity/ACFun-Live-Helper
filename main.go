//go:build wails

package main

import (
	"flag"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/wailsapp/wails/v2"
	"github.com/wailsapp/wails/v2/pkg/options"
	"github.com/wailsapp/wails/v2/pkg/options/assetserver"
)

func main() {
	if err := runDesktop(); err != nil {
		log.Print(err)
		showDesktopStartupError(err.Error())
		os.Exit(1)
	}
}

func runDesktop() error {
	profileName := flag.String("profile", defaultProfileName, "configuration profile")
	flag.Parse()
	selectedProfile, err := openProfile(*profileName)
	if err != nil {
		return err
	}
	isMini := consumeMiniLaunchToken()

	if isMini {
		go watchParentProcess()
	} else {
		lock, err := selectedProfile.lock()
		if err != nil {
			return err
		}
		defer lock.Close()
	}

	app := NewApp(selectedProfile, isMini)
	if isMini {
		app.backendURL = os.Getenv("ACLIVE_PARENT_BACKEND_URL")
		if app.backendURL == "" {
			return fmt.Errorf("悬浮窗未取得主实例的后端地址")
		}
	} else {
		if err := app.startBackend(); err != nil {
			return fmt.Errorf("无法启动内嵌后端: %w", err)
		}
		defer app.stopBackend()
	}

	appTitle := "AcFun Live Helper"
	appWidth := 1320
	appHeight := 860
	appMinWidth := 360
	appMinHeight := 640
	alwaysOnTop := false

	if isMini {
		appTitle = "AcFun Live Helper - 桌面悬浮弹幕"
		appWidth = 360
		appHeight = 580
		appMinWidth = 240
		appMinHeight = 320
		alwaysOnTop = true
	}

	var bgColour *options.RGBA
	if isMini {
		bgColour = &options.RGBA{R: 0, G: 0, B: 0, A: 0}
	} else {
		bgColour = &options.RGBA{R: 248, G: 243, B: 245, A: 255}
	}
	view := "main"
	if isMini {
		view = "mini"
	}
	webviewDataPath := filepath.Join(selectedProfile.dir, "webview", view)
	if err := os.MkdirAll(webviewDataPath, 0o700); err != nil {
		return fmt.Errorf("无法创建界面数据目录: %w", err)
	}

	appOptions := &options.App{
		Title:            appTitle,
		Width:            appWidth,
		Height:           appHeight,
		MinWidth:         appMinWidth,
		MinHeight:        appMinHeight,
		AlwaysOnTop:      alwaysOnTop,
		Frameless:        true,
		BackgroundColour: bgColour,
		AssetServer: &assetserver.Options{
			Assets: frontendFS,
		},
		OnStartup:  app.startup,
		OnShutdown: app.shutdown,
		Bind: []interface{}{
			app,
		},
		EnableDefaultContextMenu: true,
	}
	setPlatformOptions(appOptions, webviewDataPath, isMini)

	return wails.Run(appOptions)
}

func consumeMiniLaunchToken() bool {
	if os.Getenv("ACLIVE_MINI_WINDOW") != "1" {
		return false
	}

	token := os.Getenv("ACLIVE_MINI_TOKEN")
	tokenFile := os.Getenv("ACLIVE_MINI_TOKEN_FILE")
	if token == "" || tokenFile == "" {
		return false
	}

	data, err := os.ReadFile(tokenFile)
	if err != nil {
		return false
	}
	_ = os.Remove(tokenFile)
	if string(data) != token {
		return false
	}

	index := strings.LastIndex(token, "-")
	if index < 0 {
		return false
	}
	createdAt, err := strconv.ParseInt(token[index+1:], 10, 64)
	if err != nil {
		return false
	}
	age := time.Since(time.Unix(0, createdAt))
	return age >= 0 && age <= 2*time.Minute
}
