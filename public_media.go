package main

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"time"
)

func newPublicMediaClient() *http.Client {
	return &http.Client{
		Transport: &http.Transport{
			DialContext:           dialPublicMediaHost,
			TLSHandshakeTimeout:   10 * time.Second,
			ResponseHeaderTimeout: 60 * time.Second,
			IdleConnTimeout:       30 * time.Second,
		},
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= 5 {
				return errors.New("媒体地址重定向过多")
			}
			return checkPublicMediaURL(req.URL)
		},
	}
}

func checkPublicMediaURL(target *url.URL) error {
	port := target.Port()
	if (target.Scheme != "https" && target.Scheme != "http") ||
		target.User != nil || target.Hostname() == "" || (port != "" && port != "443" && port != "80") {
		return errors.New("媒体地址不是受支持的 HTTP(S) 地址")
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

type publicMediaConn struct{ net.Conn }

func (conn publicMediaConn) Read(data []byte) (int, error) {
	if err := conn.SetReadDeadline(time.Now().Add(90 * time.Second)); err != nil {
		return 0, err
	}
	return conn.Conn.Read(data)
}

func dialPublicMediaHost(ctx context.Context, network, address string) (net.Conn, error) {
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
	var lastErr error = errors.New("媒体地址未解析到公网")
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
			return publicMediaConn{conn}, nil
		}
		lastErr = err
	}
	return nil, lastErr
}

func getPublicMedia(ctx context.Context, client *http.Client, rawURL string) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return nil, errors.New("媒体地址无效")
	}
	if err := checkPublicMediaURL(req.URL); err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "Mozilla/5.0 (ACFunLiveHelper)")
	resp, err := client.Do(req)
	if err != nil {
		var requestErr *url.Error
		if errors.As(err, &requestErr) {
			err = requestErr.Err
		}
		return nil, fmt.Errorf("请求媒体失败: %w", err)
	}
	if resp.StatusCode != http.StatusOK {
		_ = resp.Body.Close()
		return nil, fmt.Errorf("媒体服务器返回 HTTP %d", resp.StatusCode)
	}
	return resp, nil
}
