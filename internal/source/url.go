package source

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"

	"soundcrate/internal/platform"
)

// LinkKind is the classification of a pasted link.
type LinkKind string

const (
	LinkTrack    LinkKind = "track"
	LinkPlaylist LinkKind = "playlist"
	LinkDirect   LinkKind = "direct"
)

// Link is a validated user-supplied link.
type Link struct {
	Raw       string
	Canonical string
	Kind      LinkKind
	Host      string
	Note      string
}

var soundcloudHosts = map[string]bool{
	"soundcloud.com":     true,
	"www.soundcloud.com": true,
	"m.soundcloud.com":   true,
}

// IsSoundCloudHost reports whether host is a supported SoundCloud web hostname.
func IsSoundCloudHost(host string) bool {
	return soundcloudHosts[strings.ToLower(host)]
}

// IsSoundCloudTrackURL accepts web track links and the ID-bound track endpoint
// returned by yt-dlp for playlist entries without a public permalink.
func IsSoundCloudTrackURL(raw, sourceID string) bool {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.User != nil || u.Port() != "" || u.RawQuery != "" || u.Fragment != "" {
		return false
	}
	if IsSoundCloudHost(u.Hostname()) {
		parts := splitPath(u.EscapedPath())
		return len(parts) == 2 && parts[0] != "sets"
	}
	return strings.EqualFold(u.Hostname(), "api-v2.soundcloud.com") &&
		sourceID != "" && strings.Trim(sourceID, "0123456789") == "" &&
		u.EscapedPath() == "/tracks/"+sourceID
}

// ParseLink validates a pasted link. SoundCloud short links are resolved with
// a bounded redirect chain and re-validated; everything else must be a public
// HTTPS URL and is treated as a direct audio link.
func ParseLink(ctx context.Context, raw string, client *http.Client) (Link, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return Link{}, errors.New("вставьте ссылку")
	}
	if strings.ContainsAny(raw, "\r\n\t ") {
		return Link{}, errors.New("ссылка не должна содержать пробелов и переносов строки")
	}
	u, err := url.Parse(raw)
	if err != nil {
		return Link{}, fmt.Errorf("некорректная ссылка: %w", err)
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme != "https" && scheme != "http" {
		return Link{}, errors.New("поддерживаются только HTTPS-ссылки")
	}
	if u.User != nil {
		return Link{}, errors.New("ссылки с логином или паролем не поддерживаются")
	}
	host := strings.ToLower(u.Hostname())
	if host == "" {
		return Link{}, errors.New("в ссылке нет имени хоста")
	}

	if host == "on.soundcloud.com" || host == "soundcloud.app.goo.gl" {
		resolved, err := resolveShortLink(ctx, raw, client)
		if err != nil {
			return Link{}, err
		}
		return parseSoundCloud(resolved)
	}
	if soundcloudHosts[host] {
		return parseSoundCloud(raw)
	}

	if scheme != "https" {
		return Link{}, errors.New("прямые ссылки должны использовать HTTPS")
	}
	if _, err := platform.ValidateHTTPSURL(raw, false); err != nil {
		return Link{}, err
	}
	return Link{Raw: raw, Canonical: raw, Kind: LinkDirect, Host: host}, nil
}

func resolveShortLink(ctx context.Context, raw string, client *http.Client) (string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, raw, nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("User-Agent", "SoundCrate/1.0 (+local desktop app)")
	req.Header.Set("Range", "bytes=0-0")
	// The client enforces HTTPS, a redirect cap and public addresses.
	resp, err := client.Do(req)
	if err != nil {
		return "", fmt.Errorf("не удалось разрешить короткую ссылку: %w", err)
	}
	_, _ = io.CopyN(io.Discard, resp.Body, 4096)
	_ = resp.Body.Close()
	final := resp.Request.URL
	if !soundcloudHosts[strings.ToLower(final.Hostname())] {
		return "", fmt.Errorf("короткая ссылка ведёт на неожиданный сайт: %s", final.Hostname())
	}
	return final.String(), nil
}

func parseSoundCloud(raw string) (Link, error) {
	u, err := url.Parse(raw)
	if err != nil {
		return Link{}, fmt.Errorf("некорректная ссылка SoundCloud: %w", err)
	}
	if u.Scheme != "https" {
		u.Scheme = "https"
	}
	if u.User != nil {
		return Link{}, errors.New("ссылки с логином или паролем не поддерживаются")
	}
	host := strings.ToLower(u.Hostname())
	if !soundcloudHosts[host] {
		return Link{}, fmt.Errorf("неподдерживаемый домен SoundCloud: %s", host)
	}
	u.Host = "soundcloud.com"
	u.Fragment = ""
	parts := splitPath(u.Path)
	query := u.Query()
	inSet := query.Get("in")
	u.RawQuery = ""
	path := "/" + strings.Join(parts, "/")

	link := Link{Raw: raw, Canonical: "https://soundcloud.com" + path, Host: "soundcloud.com"}
	if len(parts) == 0 {
		return Link{}, errors.New("ссылка ведёт на главную страницу, а не на трек или плейлист")
	}
	for _, p := range parts {
		if p == "." || p == ".." || strings.ContainsAny(p, `\/`) {
			return Link{}, errors.New("некорректный путь ссылки")
		}
	}
	switch {
	case len(parts) >= 2 && parts[0] == "sets":
		link.Kind = LinkPlaylist
	case len(parts) >= 3 && parts[1] == "sets":
		link.Kind = LinkPlaylist
	case len(parts) == 1:
		link.Kind = LinkPlaylist
		link.Note = "Ссылка ведёт на страницу автора: будут доступны все его публичные треки."
	case len(parts) == 2:
		link.Kind = LinkTrack
	default:
		link.Kind = LinkTrack
	}
	if link.Kind == LinkTrack && inSet != "" {
		link.Note = "Это трек из плейлиста. Будет выбран только этот трек; весь плейлист можно открыть отдельной ссылкой."
	}
	if len(link.Canonical) > 2048 {
		return Link{}, errors.New("слишком длинная ссылка SoundCloud")
	}
	return link, nil
}

func splitPath(p string) []string {
	p = strings.Trim(p, "/")
	if p == "" {
		return nil
	}
	raw := strings.Split(p, "/")
	out := make([]string, 0, len(raw))
	for _, part := range raw {
		part = strings.TrimSpace(part)
		if part != "" {
			out = append(out, part)
		}
	}
	return out
}
