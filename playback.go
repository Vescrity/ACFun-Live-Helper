package main

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"
)

type playbackDownload struct {
	name     string
	client   *http.Client
	body     io.ReadCloser
	reader   io.Reader
	segments []string
}

func (a *App) openPlayback(ctx context.Context, userID, liveID, suggestedName string) (*playbackDownload, error) {
	if a.isMini || a.backendServer == nil {
		return nil, errors.New("录播下载需要主实例")
	}
	info, err := a.backendServer.Playback(ctx, userID, liveID)
	if err != nil {
		return nil, err
	}
	if info == nil || (info.URL == "" && info.BackupURL == "") {
		return nil, errors.New("该场没有可下载的录播")
	}
	client := newPlaybackHTTPClient()
	for index, source := range []string{info.URL, info.BackupURL} {
		if source == "" || (index != 0 && source == info.URL) {
			continue
		}
		download, openErr := readPlayback(ctx, client, source, suggestedName)
		if openErr == nil {
			return download, nil
		}
		err = openErr
	}
	client.CloseIdleConnections()
	return nil, err
}

func readPlayback(ctx context.Context, client *http.Client, source, suggestedName string) (*playbackDownload, error) {
	resp, err := playbackGet(ctx, client, source)
	if err != nil {
		return nil, err
	}
	reader := bufio.NewReader(resp.Body)
	preview, err := reader.Peek(512)
	if err != nil && !errors.Is(err, io.EOF) {
		_ = resp.Body.Close()
		return nil, fmt.Errorf("读取录播响应: %w", err)
	}
	if len(preview) == 0 {
		_ = resp.Body.Close()
		return nil, errors.New("录播为空")
	}
	name := sanitizePlaybackFileName(suggestedName)
	if isMediaPlaylist(resp, preview) {
		defer resp.Body.Close()
		segments, err := parseM3U8Segments(reader, resp.Request.URL)
		if err != nil {
			return nil, err
		}
		return &playbackDownload{name: name + ".ts", client: client, segments: segments}, nil
	}

	ext := strings.ToLower(filepath.Ext(resp.Request.URL.Path))
	contentType := http.DetectContentType(preview)
	switch {
	case contentType == "video/mp4":
		ext = ".mp4"
	case bytes.HasPrefix(preview, []byte("FLV")):
		ext = ".flv"
	case preview[0] == 0x47:
		ext = ".ts"
	case strings.HasPrefix(contentType, "text/") || contentType == "application/pdf":
		_ = resp.Body.Close()
		return nil, errors.New("录播地址未返回视频")
	}
	if ext != ".mp4" && ext != ".flv" && ext != ".ts" {
		_ = resp.Body.Close()
		return nil, errors.New("不支持该录播的媒体格式")
	}
	return &playbackDownload{name: name + ext, client: client, body: resp.Body, reader: reader}, nil
}

func (p *playbackDownload) Close() {
	if p.body != nil {
		_ = p.body.Close()
	}
	p.client.CloseIdleConnections()
}

func (p *playbackDownload) save(ctx context.Context, file *os.File) error {
	defer file.Close()
	if err := p.writeTo(ctx, file); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := file.Sync(); err != nil {
		return err
	}
	return file.Close()
}

func (p *playbackDownload) saveAs(ctx context.Context, filename string) error {
	file, err := os.CreateTemp(filepath.Dir(filename), ".playback-*")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	if err := p.save(ctx, file); err != nil {
		return err
	}
	return os.Rename(file.Name(), filename)
}

func (p *playbackDownload) writeTo(ctx context.Context, output io.Writer) error {
	if p.reader != nil {
		if _, err := io.Copy(output, p.reader); err != nil {
			return fmt.Errorf("保存录播: %w", err)
		}
		return nil
	}
	for i, source := range p.segments {
		if err := p.copySegment(ctx, output, source); err != nil {
			return fmt.Errorf("录播第 %d/%d 段: %w", i+1, len(p.segments), err)
		}
	}
	return nil
}

func (p *playbackDownload) copySegment(ctx context.Context, output io.Writer, source string) error {
	resp, err := playbackGet(ctx, p.client, source)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	reader := bufio.NewReader(resp.Body)
	first, err := reader.Peek(1)
	if err != nil || first[0] != 0x47 {
		return errors.New("录播分段不是 MPEG-TS 视频")
	}
	_, err = io.Copy(output, reader)
	return err
}

func isMediaPlaylist(resp *http.Response, preview []byte) bool {
	return strings.HasSuffix(strings.ToLower(resp.Request.URL.Path), ".m3u8") ||
		strings.Contains(strings.ToLower(resp.Header.Get("Content-Type")), "mpegurl") ||
		bytes.HasPrefix(bytes.TrimSpace(preview), []byte("#EXTM3U"))
}

func newPlaybackHTTPClient() *http.Client {
	return &http.Client{
		Transport: &http.Transport{
			DialContext:           dialPlaybackHost,
			TLSHandshakeTimeout:   10 * time.Second,
			ResponseHeaderTimeout: 60 * time.Second,
			IdleConnTimeout:       30 * time.Second,
		},
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= 5 {
				return errors.New("录播地址重定向过多")
			}
			return checkPlaybackURL(req.URL)
		},
	}
}

func checkPlaybackURL(target *url.URL) error {
	port := target.Port()
	if (target.Scheme != "https" && target.Scheme != "http") ||
		target.User != nil || target.Hostname() == "" || (port != "" && port != "443" && port != "80") {
		return errors.New("录播地址不是受支持的 HTTP(S) 地址")
	}
	return nil
}

var nonPublicMediaRanges = []netip.Prefix{
	netip.MustParsePrefix("0.0.0.0/8"),
	netip.MustParsePrefix("100.64.0.0/10"),
	netip.MustParsePrefix("192.0.0.0/24"),
	netip.MustParsePrefix("198.18.0.0/15"),
	netip.MustParsePrefix("240.0.0.0/4"),
}

var globalIPv6 = netip.MustParsePrefix("2000::/3")

type playbackConn struct{ net.Conn }

func (conn playbackConn) Read(data []byte) (int, error) {
	if err := conn.SetReadDeadline(time.Now().Add(90 * time.Second)); err != nil {
		return 0, err
	}
	return conn.Conn.Read(data)
}

func dialPlaybackHost(ctx context.Context, network, address string) (net.Conn, error) {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	host, port, err := net.SplitHostPort(address)
	if err != nil {
		return nil, err
	}
	addresses, err := net.DefaultResolver.LookupNetIP(ctx, "ip", host)
	if err != nil {
		return nil, err
	}
	var lastErr error = errors.New("录播地址未解析到公网")
	for _, addr := range addresses {
		addr = addr.Unmap()
		if !addr.IsGlobalUnicast() || addr.IsPrivate() || (addr.Is6() && !globalIPv6.Contains(addr)) {
			continue
		}
		blocked := false
		for _, prefix := range nonPublicMediaRanges {
			blocked = blocked || prefix.Contains(addr)
		}
		if blocked {
			continue
		}
		dialer := net.Dialer{Timeout: 5 * time.Second}
		conn, err := dialer.DialContext(ctx, network, net.JoinHostPort(addr.String(), port))
		if err == nil {
			return playbackConn{conn}, nil
		}
		lastErr = err
	}
	return nil, lastErr
}

func playbackGet(ctx context.Context, client *http.Client, rawURL string) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return nil, errors.New("录播地址无效")
	}
	if err := checkPlaybackURL(req.URL); err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "Mozilla/5.0 (ACFunLiveHelper)")
	resp, err := client.Do(req)
	if err != nil {
		var requestErr *url.Error
		if errors.As(err, &requestErr) {
			err = requestErr.Err
		}
		return nil, fmt.Errorf("请求录播失败: %w", err)
	}
	if resp.StatusCode != http.StatusOK {
		_ = resp.Body.Close()
		return nil, fmt.Errorf("录播服务器返回 HTTP %d", resp.StatusCode)
	}
	return resp, nil
}

func parseM3U8Segments(reader io.Reader, base *url.URL) ([]string, error) {
	const maxPlaylistBytes = 4 << 20
	input := &io.LimitedReader{R: reader, N: maxPlaylistBytes + 1}
	scanner := bufio.NewScanner(input)
	if !scanner.Scan() || strings.TrimSpace(scanner.Text()) != "#EXTM3U" {
		return nil, errors.New("录播索引格式无效")
	}
	var segments []string
	end := false
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		switch {
		case line == "#EXT-X-ENDLIST":
			end = true
		case strings.HasPrefix(line, "#EXT-X-STREAM-INF"), strings.HasPrefix(line, "#EXT-X-MAP"),
			strings.HasPrefix(line, "#EXT-X-BYTERANGE"), strings.HasPrefix(line, "#EXT-X-I-FRAMES-ONLY"),
			strings.HasPrefix(line, "#EXT-X-KEY:") && line != "#EXT-X-KEY:METHOD=NONE":
			return nil, errors.New("仅支持未加密的 MPEG-TS 录播索引")
		}
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		u, err := url.Parse(line)
		if err != nil {
			return nil, errors.New("录播索引包含无效分段地址")
		}
		abs := base.ResolveReference(u).String()
		segments = append(segments, abs)
	}
	if err := scanner.Err(); err != nil {
		return nil, err
	}
	if input.N == 0 {
		return nil, errors.New("录播索引过大")
	}
	if !end || len(segments) == 0 {
		return nil, errors.New("未取得完整的录播索引")
	}
	return segments, nil
}

func sanitizePlaybackFileName(name string) string {
	const forbidden = "<>:\"/\\|?*"
	mapped := strings.Map(func(r rune) rune {
		if r < 0x20 {
			return '_'
		}
		if strings.ContainsRune(forbidden, r) {
			return '_'
		}
		return r
	}, name)
	mapped = strings.Trim(strings.TrimSpace(mapped), ".")
	if mapped == "" {
		mapped = "playback"
	}
	for offset := range mapped {
		if offset >= 180 {
			mapped = mapped[:offset]
			break
		}
	}
	if !filepath.IsLocal(mapped + ".mp4") {
		return "playback"
	}
	return mapped
}
