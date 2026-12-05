package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"image"
	"image/color"
	_ "image/gif"
	_ "image/jpeg"
	"image/png"
	"io"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"aclivehelper/backend"
	"golang.org/x/image/draw"
	_ "golang.org/x/image/webp"
)

const coverByteLimit = 16 << 20
const coverPixelLimit = 24_000_000

type coverFormat struct {
	ext  string
	mime string
}

var coverFormats = map[string]coverFormat{
	"jpeg": {".jpg", "image/jpeg"},
	"png":  {".png", "image/png"},
	"gif":  {".gif", "image/gif"},
	"webp": {".webp", "image/webp"},
}

var coverRefPattern = regexp.MustCompile(`^cover-[0-9a-f]{64}\.(jpg|png|gif|webp)$`)

func readBoundedCover(r io.Reader) ([]byte, error) {
	data, err := io.ReadAll(io.LimitReader(r, coverByteLimit+1))
	if err != nil {
		return nil, fmt.Errorf("读取封面图片: %w", err)
	}
	if len(data) == 0 || len(data) > coverByteLimit {
		return nil, errors.New("封面图片必须非空且不超过 16 MiB")
	}
	return data, nil
}

func decodeCover(data []byte) (image.Image, coverFormat, error) {
	cfg, name, err := image.DecodeConfig(bytes.NewReader(data))
	format, supported := coverFormats[name]
	if err != nil || !supported {
		return nil, coverFormat{}, errors.New("封面必须为有效的 JPEG、PNG、WebP 或 GIF 图片")
	}
	if cfg.Width <= 0 || cfg.Height <= 0 || cfg.Width > coverPixelLimit/cfg.Height {
		return nil, coverFormat{}, errors.New("封面像素数不能超过 2400 万")
	}
	decoded, _, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		return nil, coverFormat{}, fmt.Errorf("封面图片损坏: %w", err)
	}
	return decoded, format, nil
}

func coverReference(data []byte, ext string) string {
	return fmt.Sprintf("cover-%x%s", sha256.Sum256(data), ext)
}

func (a *App) coverDirectory(create bool) (string, error) {
	if a.isMini {
		return "", errors.New("悬浮窗不能管理封面")
	}
	dir := filepath.Join(a.profile.dir, "covers")
	if create {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return "", err
		}
	}
	info, err := os.Lstat(dir)
	if err != nil {
		return "", err
	}
	if !info.IsDir() {
		return "", errors.New("封面目录不可用")
	}
	return dir, nil
}

func (a *App) importCover(r io.Reader) (string, error) {
	if a.isMini {
		return "", errors.New("悬浮窗不能导入封面")
	}
	data, err := readBoundedCover(r)
	if err != nil {
		return "", err
	}
	_, format, err := decodeCover(data)
	if err != nil {
		return "", err
	}
	dir, err := a.coverDirectory(true)
	if err != nil {
		return "", err
	}
	ref := coverReference(data, format.ext)
	if _, _, err := a.readStoredCover(ref); err == nil {
		return ref, nil
	}
	if err := replaceProfileFile(filepath.Join(dir, ref), data); err != nil {
		return "", fmt.Errorf("保存封面图片: %w", err)
	}
	return ref, nil
}

func (a *App) importSelectedCover(path string) (string, error) {
	info, err := os.Stat(path)
	if err != nil {
		return "", err
	}
	if !info.Mode().IsRegular() || info.Size() > coverByteLimit {
		return "", errors.New("请选择不超过 16 MiB 的普通图片文件")
	}
	file, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer file.Close()
	if opened, err := file.Stat(); err != nil || !os.SameFile(info, opened) {
		return "", errors.New("所选图片已变化，请重新选择")
	}
	return a.importCover(file)
}

func (a *App) importCoverURL(ctx context.Context, raw string) (string, error) {
	if a.isMini {
		return "", errors.New("悬浮窗不能导入封面")
	}
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	client := newPublicMediaClient()
	defer client.CloseIdleConnections()
	response, err := getPublicMedia(ctx, client, strings.TrimSpace(raw))
	if err != nil {
		return "", fmt.Errorf("导入网络封面: %w", err)
	}
	defer response.Body.Close()
	if response.ContentLength > coverByteLimit {
		return "", errors.New("封面图片不能超过 16 MiB")
	}
	return a.importCover(response.Body)
}

func (a *App) ImportCoverURL(url string) (string, error) {
	return a.importCoverURL(a.ctx, url)
}

func (a *App) readStoredCover(ref string) ([]byte, coverFormat, error) {
	if !coverRefPattern.MatchString(ref) {
		return nil, coverFormat{}, errors.New("请选择或导入当前配置的封面图片")
	}
	dir, err := a.coverDirectory(false)
	if err != nil {
		return nil, coverFormat{}, err
	}
	path := filepath.Join(dir, ref)
	before, err := os.Lstat(path)
	if err != nil || !before.Mode().IsRegular() || before.Size() > coverByteLimit {
		return nil, coverFormat{}, errors.New("找不到可用的封面，请重新导入")
	}
	file, err := os.Open(path)
	if err != nil {
		return nil, coverFormat{}, err
	}
	defer file.Close()
	if info, err := file.Stat(); err != nil || !os.SameFile(before, info) {
		return nil, coverFormat{}, errors.New("封面文件已变化，请重新导入")
	}
	data, err := readBoundedCover(file)
	if err != nil {
		return nil, coverFormat{}, err
	}
	ext := filepath.Ext(ref)
	if coverReference(data, ext) != ref {
		return nil, coverFormat{}, errors.New("封面文件已变化，请重新导入")
	}
	for _, format := range coverFormats {
		if format.ext == ext {
			return data, format, nil
		}
	}
	return nil, coverFormat{}, errors.New("不支持此封面格式")
}

func (a *App) ReadCoverFile(ref string) (string, error) {
	data, format, err := a.readStoredCover(ref)
	if err != nil {
		return "", err
	}
	return "data:" + format.mime + ";base64," + base64.StdEncoding.EncodeToString(data), nil
}

func (a *App) prepareCover(ctx context.Context, selection backend.CoverSelection) (string, func(), error) {
	if err := ctx.Err(); err != nil {
		return "", nil, err
	}
	data, format, err := a.readStoredCover(selection.Ref)
	if err != nil {
		return "", nil, err
	}
	if selection.Crop != nil && format.ext != ".gif" {
		img, _, err := decodeCover(data)
		if err != nil {
			return "", nil, err
		}
		var cropped bytes.Buffer
		if err := png.Encode(&cropped, cropCover(img, *selection.Crop)); err != nil {
			return "", nil, fmt.Errorf("生成裁剪后的封面: %w", err)
		}
		data, format = cropped.Bytes(), coverFormats["png"]
	}
	if err := ctx.Err(); err != nil {
		return "", nil, err
	}
	file, err := os.CreateTemp("", "aclive-cover-*"+format.ext)
	if err != nil {
		return "", nil, err
	}
	name := file.Name()
	cleanup := func() { _ = os.Remove(name) }
	_, writeErr := file.Write(data)
	if err := errors.Join(writeErr, file.Close()); err != nil {
		cleanup()
		return "", nil, err
	}
	return name, cleanup, nil
}

func cropCover(source image.Image, crop backend.CoverCrop) image.Image {
	destination := image.Rect(0, 0, 1280, 800)
	if crop.Aspect == "16:9" {
		destination.Max.Y = 720
	}
	aspect := float64(destination.Dx()) / float64(destination.Dy())
	bounds := source.Bounds()
	w, h := float64(bounds.Dx()), float64(bounds.Dy())
	cropWidth := math.Min(w, h*aspect) / clampCrop(crop.Zoom, 1, 3, 1)
	cropHeight := cropWidth / aspect
	x := float64(bounds.Min.X) + (w-cropWidth)*clampCrop(crop.X, 0, 100, 50)/100
	y := float64(bounds.Min.Y) + (h-cropHeight)*clampCrop(crop.Y, 0, 100, 50)/100
	region := image.Rect(int(math.Floor(x)), int(math.Floor(y)), int(math.Ceil(x+cropWidth)), int(math.Ceil(y+cropHeight))).Intersect(bounds)
	output := image.NewRGBA(destination)
	draw.Draw(output, destination, image.NewUniform(color.RGBA{255, 250, 250, 255}), image.Point{}, draw.Src)
	draw.ApproxBiLinear.Scale(output, destination, source, region, draw.Over, nil)
	return output
}

func clampCrop(value, low, high, fallback float64) float64 {
	if math.IsNaN(value) || math.IsInf(value, 0) {
		return fallback
	}
	return math.Max(low, math.Min(high, value))
}
