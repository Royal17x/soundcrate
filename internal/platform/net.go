package platform

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// ErrPrivateAddress marks URLs that resolve to loopback, private, link-local
// or otherwise non-public addresses.
var ErrPrivateAddress = errors.New("адрес ведёт во внутреннюю сеть")

// ValidateHTTPSURL parses a user-supplied URL and rejects non-HTTPS schemes,
// credentials, empty hosts and IP literals in private ranges. Host names are
// resolved by the dialer at connection time as well, which closes the DNS
// rebinding window.
func ValidateHTTPSURL(raw string, allowPrivate bool) (*url.URL, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil, errors.New("пустая ссылка")
	}
	if len(raw) > 4096 {
		return nil, errors.New("ссылка слишком длинная")
	}
	u, err := url.Parse(raw)
	if err != nil {
		return nil, fmt.Errorf("некорректная ссылка: %w", err)
	}
	if u.Scheme != "https" {
		return nil, errors.New("поддерживаются только HTTPS-ссылки")
	}
	if u.User != nil {
		return nil, errors.New("ссылки с логином или паролем не поддерживаются")
	}
	host := u.Hostname()
	if host == "" {
		return nil, errors.New("в ссылке нет имени хоста")
	}
	if strings.EqualFold(host, "localhost") || strings.HasSuffix(strings.ToLower(host), ".local") {
		return nil, ErrPrivateAddress
	}
	if ip := net.ParseIP(host); ip != nil && !allowPrivate && !IsPublicIP(ip) {
		return nil, ErrPrivateAddress
	}
	return u, nil
}

// IsPublicIP reports whether ip is globally routable. Loopback, private,
// link-local, multicast, unspecified and documentation ranges are rejected.
func IsPublicIP(ip net.IP) bool {
	if ip == nil {
		return false
	}
	if ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() ||
		ip.IsLinkLocalMulticast() || ip.IsMulticast() || ip.IsUnspecified() {
		return false
	}
	if v4 := ip.To4(); v4 != nil {
		// 0.0.0.0/8, 100.64.0.0/10 (CGNAT), 192.0.0.0/24, 198.18.0.0/15,
		// 240.0.0.0/4.
		switch {
		case v4[0] == 0:
			return false
		case v4[0] == 100 && v4[1] >= 64 && v4[1] <= 127:
			return false
		case v4[0] == 192 && v4[1] == 0 && v4[2] == 0:
			return false
		case v4[0] == 198 && (v4[1] == 18 || v4[1] == 19):
			return false
		case v4[0] >= 240:
			return false
		}
	}
	return true
}

// NewSafeHTTPClient returns an HTTPS-only client with a redirect limit and a
// dialer that re-checks every resolved address.
func NewSafeHTTPClient(timeout time.Duration, allowPrivate bool) *http.Client {
	dialer := &net.Dialer{Timeout: 15 * time.Second, KeepAlive: 30 * time.Second}
	transport := &http.Transport{
		ForceAttemptHTTP2:     true,
		MaxIdleConns:          16,
		IdleConnTimeout:       60 * time.Second,
		TLSHandshakeTimeout:   15 * time.Second,
		ResponseHeaderTimeout: 30 * time.Second,
		DialContext: func(ctx context.Context, network, address string) (net.Conn, error) {
			host, port, err := net.SplitHostPort(address)
			if err != nil {
				return nil, err
			}
			ips, err := net.DefaultResolver.LookupIPAddr(ctx, host)
			if err != nil {
				return nil, err
			}
			var lastErr error
			for _, candidate := range ips {
				if !allowPrivate && !IsPublicIP(candidate.IP) {
					lastErr = ErrPrivateAddress
					continue
				}
				conn, err := dialer.DialContext(ctx, network, net.JoinHostPort(candidate.IP.String(), port))
				if err == nil {
					return conn, nil
				}
				lastErr = err
			}
			if lastErr == nil {
				lastErr = fmt.Errorf("не удалось разрешить %s", host)
			}
			return nil, lastErr
		},
	}
	return &http.Client{
		Transport: transport,
		Timeout:   timeout,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= 5 {
				return errors.New("слишком много перенаправлений")
			}
			if _, err := ValidateHTTPSURL(req.URL.String(), allowPrivate); err != nil {
				return err
			}
			return nil
		},
	}
}
