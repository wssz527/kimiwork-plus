package hotpatch

import (
	"context"
	"crypto/ed25519"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

const (
	defaultCheckTimeout = 10 * time.Second
	defaultStallTimeout = 35 * time.Second
)

var errFeedMissing = errors.New("hotpatch manifest not found")

type feed struct {
	name string
	url  string
}

type candidate struct {
	manifest Manifest
	feed     feed
	artifact string
}

func (m *Manager) feeds(channel string) []feed {
	if m.opts.FeedURL != "" {
		return []feed{{name: "feed", url: m.opts.FeedURL}}
	}
	filename := "hotpatch-manifest.json"
	if channel != "stable" {
		filename = "hotpatch-manifest-" + channel + ".json"
	}
	feeds := make([]feed, 0, 2)
	if base := m.opts.MirrorBase; base != "" {
		feeds = append(feeds, feed{name: "cnb", url: base + "/" + m.opts.GitHubRepo + "/-/releases/latest/download/" + filename})
	}
	return append(feeds, feed{name: "github", url: m.opts.GitHubWebBase + "/" + m.opts.GitHubRepo + "/releases/latest/download/" + filename})
}

func (m *Manager) fetchManifest(ctx context.Context, source feed, channel string) (*candidate, error) {
	ctx, cancel := context.WithTimeout(ctx, m.opts.CheckSourceTimeout)
	defer cancel()
	data, err := m.fetch(ctx, source.url, MaxManifestSize, 0)
	if err != nil {
		return nil, err
	}
	manifest, err := parseManifest(data)
	if err != nil {
		return nil, err
	}
	if manifest.Channel != channel {
		return nil, errors.New("hotpatch manifest channel mismatch")
	}
	digest, signature, _ := manifest.Artifact.proof()
	if !ed25519.Verify(m.pubKey, digest, signature) {
		return nil, errors.New("hotpatch manifest Ed25519 signature verification failed")
	}
	base, _ := parseHTTPURL(source.url)
	artifact, err := base.Parse(manifest.Artifact.URL)
	if err != nil || !allowedDestination(base, artifact) {
		return nil, errors.New("hotpatch artifact points outside the release origin")
	}
	return &candidate{manifest: manifest, feed: source, artifact: artifact.String()}, nil
}

func (m *Manager) fetch(ctx context.Context, raw string, limit int64, stallTimeout time.Duration) ([]byte, error) {
	target, err := parseHTTPURL(raw)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target.String(), nil)
	if err != nil {
		return nil, err
	}
	resp, err := m.client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound {
		return nil, errFeedMissing
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("unexpected hotpatch response HTTP %d", resp.StatusCode)
	}
	if resp.ContentLength > limit {
		return nil, errors.New("hotpatch response exceeds size limit")
	}
	var body io.Reader = resp.Body
	if stallTimeout > 0 {
		body = stalledReader{body, stallTimeout, cancel}
	}
	data, err := io.ReadAll(io.LimitReader(body, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > limit {
		return nil, errors.New("hotpatch response exceeds size limit")
	}
	return data, nil
}

type stalledReader struct {
	body    io.Reader
	timeout time.Duration
	cancel  context.CancelFunc
}

func (r stalledReader) Read(p []byte) (int, error) {
	timer := time.AfterFunc(r.timeout, r.cancel)
	defer timer.Stop()
	return r.body.Read(p)
}

func parseHTTPURL(raw string) (*url.URL, error) {
	u, err := url.Parse(raw)
	if err != nil || !validHTTPURL(u) {
		return nil, errors.New("invalid hotpatch HTTP URL")
	}
	return u, nil
}

func validHTTPURL(u *url.URL) bool {
	return u != nil && (u.Scheme == "https" || u.Scheme == "http") && u.Hostname() != "" && u.User == nil && u.Fragment == ""
}

func allowedDestination(from, to *url.URL) bool {
	if !validHTTPURL(to) || (from.Scheme == "https" && to.Scheme != "https") {
		return false
	}
	if strings.EqualFold(from.Host, to.Host) {
		return true
	}
	if from.Scheme != "https" || to.Scheme != "https" || to.Port() != "" {
		return false
	}
	host := strings.ToLower(to.Hostname())
	switch strings.ToLower(from.Hostname()) {
	case "github.com":
		return host == "release-assets.githubusercontent.com" || host == "objects.githubusercontent.com"
	case "cnb.cool":
		return strings.HasSuffix(host, ".cnb.cool")
	default:
		return false
	}
}

func hotpatchClient(base *http.Client) *http.Client {
	client := http.Client{Timeout: 60 * time.Second}
	if base != nil {
		client = *base
	}
	client.Jar = nil
	transport := client.Transport
	if transport == nil {
		transport = http.DefaultTransport
	}
	if t, ok := transport.(*http.Transport); ok {
		clone := t.Clone()
		if clone.ResponseHeaderTimeout == 0 {
			clone.ResponseHeaderTimeout = 20 * time.Second
		}
		client.Transport = clone
	}
	checkRedirect := client.CheckRedirect
	client.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		if len(via) >= 10 || !allowedDestination(via[0].URL, req.URL) ||
			(via[len(via)-1].URL.Scheme == "https" && req.URL.Scheme != "https") {
			return errors.New("hotpatch redirect refused")
		}
		if checkRedirect != nil {
			if err := checkRedirect(req, via); err != nil {
				return err
			}
		}
		req.Header = make(http.Header)
		return nil
	}
	return &client
}
