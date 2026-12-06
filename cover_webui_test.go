//go:build !wails

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"image"
	"image/color"
	"image/draw"
	"image/gif"
	"image/png"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"aclivehelper/backend"
)

func TestCoverImportSharesValidationAndProducesAnIsolatedCrop(t *testing.T) {
	img := image.NewRGBA(image.Rect(0, 0, 160, 100))
	red := color.RGBA{220, 0, 0, 255}
	blue := color.RGBA{0, 0, 220, 255}
	draw.Draw(img, image.Rect(0, 0, 80, 100), image.NewUniform(red), image.Point{}, draw.Src)
	draw.Draw(img, image.Rect(80, 0, 160, 100), image.NewUniform(blue), image.Point{}, draw.Src)
	var source bytes.Buffer
	if err := png.Encode(&source, img); err != nil {
		t.Fatal(err)
	}
	app := NewApp(profile{dir: t.TempDir()}, false)
	t.Cleanup(app.cancel)
	mux := http.NewServeMux()
	t.Cleanup(registerWebUIHandlers(mux, app))
	instance := fetchWebUIInstance(t, mux)
	post := func(data []byte) *httptest.ResponseRecorder {
		request := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:15369/api/cover/import", bytes.NewReader(data))
		request.Header.Set("Content-Type", "application/octet-stream")
		request.Header.Set("X-ACLIVE-Instance", instance)
		response := httptest.NewRecorder()
		mux.ServeHTTP(response, request)
		return response
	}
	if response := post([]byte("not an image")); response.Code != http.StatusBadRequest {
		t.Fatalf("invalid image was not rejected: %d", response.Code)
	}
	response := post(source.Bytes())
	var imported struct {
		Ref string `json:"ref"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &imported); response.Code != http.StatusOK || err != nil || imported.Ref == "" {
		t.Fatalf("WebUI import failed: %d %s (%v)", response.Code, response.Body, err)
	}
	selected := filepath.Join(t.TempDir(), "selected.png")
	if err := os.WriteFile(selected, source.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := app.ReadCoverFile(selected); err == nil {
		t.Fatal("preview accepted a path instead of a managed reference")
	}
	if nativeRef, err := app.importSelectedCover(selected); nativeRef != imported.Ref || err != nil {
		t.Fatalf("native selection did not use the same import: %q (%v)", nativeRef, err)
	}
	other := NewApp(profile{dir: t.TempDir()}, false)
	t.Cleanup(other.cancel)
	if _, err := other.ReadCoverFile(imported.Ref); err == nil {
		t.Fatal("a different profile could read the image")
	}
	request := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:15369/api/cover/"+imported.Ref+"?instance="+instance, nil)
	preview := httptest.NewRecorder()
	mux.ServeHTTP(preview, request)
	if preview.Code != http.StatusOK || preview.Header().Get("Content-Type") != "image/png" || !bytes.Equal(preview.Body.Bytes(), source.Bytes()) {
		t.Fatalf("managed preview did not return the original PNG: %d", preview.Code)
	}
	path, cleanup, err := app.prepareCover(context.Background(), backend.CoverSelection{
		Ref: imported.Ref, Crop: &backend.CoverCrop{X: 0, Y: 0, Zoom: 2, Aspect: "16:10"},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer cleanup()
	encoded, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	cropped, err := png.Decode(bytes.NewReader(encoded))
	if err != nil {
		t.Fatal(err)
	}
	if cropped.Bounds() != image.Rect(0, 0, 1280, 800) || color.RGBAModel.Convert(cropped.At(1199, 400)) != red {
		t.Fatalf("the server did not crop to the selected left edge: bounds=%v pixel=%v", cropped.Bounds(), cropped.At(1199, 400))
	}
}

func TestCoverUploadPreservesAnimatedGIF(t *testing.T) {
	app := NewApp(profile{dir: t.TempDir()}, false)
	t.Cleanup(app.cancel)
	palette := color.Palette{color.Black, color.White}
	frame := func(index uint8) *image.Paletted {
		img := image.NewPaletted(image.Rect(0, 0, 2, 2), palette)
		img.SetColorIndex(1, 1, index)
		return img
	}
	var animation bytes.Buffer
	if err := gif.EncodeAll(&animation, &gif.GIF{Image: []*image.Paletted{frame(1), frame(0)}, Delay: []int{10, 10}}); err != nil {
		t.Fatal(err)
	}
	ref, err := app.importCover(bytes.NewReader(animation.Bytes()))
	if err != nil {
		t.Fatal(err)
	}
	path, cleanup, err := app.prepareCover(context.Background(), backend.CoverSelection{
		Ref: ref, Crop: &backend.CoverCrop{Zoom: 2, Aspect: "16:9"},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer cleanup()
	data, err := os.ReadFile(path)
	if err != nil || filepath.Ext(path) != ".gif" || !bytes.Equal(data, animation.Bytes()) {
		t.Fatalf("the upload lost or changed GIF frames: %v", err)
	}
}
