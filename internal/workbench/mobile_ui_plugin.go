package workbench

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"sync"
	"time"

	"github.com/Lee-xeo/Claude-Cage/internal/appupdate/catalog"
	"github.com/Lee-xeo/Claude-Cage/internal/diagnostics"
	"github.com/Lee-xeo/Claude-Cage/internal/mobilelink"
	"github.com/Lee-xeo/Claude-Cage/internal/version"
)

// This plugin replaces the entire workbench, unlike an extension's mobile
// views. Only the release key can publish it. The index is a list of signed
// manifests, one per compatibility floor. The package is the gzip of each
// listed file in order, with no paths to extract or programs to install.
const (
	mobileUIFeed          = "https://raw.githubusercontent.com/HSGhost-stack/cage-plugins/main/mobile-ui/"
	mobileUIIndexLimit    = 2 << 20
	mobileUIPackageLimit  = 20 << 20
	mobileUICheckInterval = 15 * time.Minute
	mobileUIWait          = 2 * time.Second
)

var mobileUIVersion = regexp.MustCompile(`^(0|[1-9][0-9]{0,8})\.(0|[1-9][0-9]{0,8})\.(0|[1-9][0-9]{0,8})$`)

type mobileUICandidate struct {
	reply  mobilelink.UIManifestReply
	list   mobilelink.UIManifest
	digest string
}

// The immutable verified snapshot stays pinned to each phone until its
// next handshake. A concurrent download cannot mix releases on a phone.
type mobileUIPlugin struct {
	mobileUICandidate
	files map[string][]byte
}

type mobileUIUpdates struct {
	mu       sync.Mutex
	loaded   bool
	current  *mobileUIPlugin
	checking chan struct{}
	next     time.Time
}

type mobileUIFeedClient struct {
	base, host, bundled, cache string
	client                     *http.Client
	verify                     func([]byte, []byte) error
}

func (f mobileUIFeedClient) candidate(reply mobilelink.UIManifestReply, installed string) (mobileUICandidate, bool) {
	raw, err := base64.StdEncoding.DecodeString(reply.Manifest)
	if err != nil || len(raw) == 0 {
		return mobileUICandidate{}, false
	}
	signature, err := base64.StdEncoding.DecodeString(reply.Signature)
	if err != nil || f.verify(raw, signature) != nil {
		return mobileUICandidate{}, false
	}
	m, err := mobilelink.ParseUIManifest(raw)
	if err != nil || !mobileUIVersion.MatchString(m.PluginVersion) || !mobileUIVersion.MatchString(m.MinCage) ||
		!version.AtLeast(f.host, m.MinCage) || version.AtLeast(installed, m.PluginVersion) {
		return mobileUICandidate{}, false
	}
	hash := sha256.Sum256(raw)
	return mobileUICandidate{reply: reply, list: m, digest: hex.EncodeToString(hash[:])}, true
}

func (candidate mobileUICandidate) unpack(data []byte) (*mobileUIPlugin, error) {
	reader, err := gzip.NewReader(bytes.NewReader(data))
	if err != nil {
		return nil, err
	}
	defer reader.Close()
	files := make(map[string][]byte, len(candidate.list.Files))
	for _, item := range candidate.list.Files {
		// ParseUIManifest has already bounded each file and their total.
		body := make([]byte, item.Size)
		if _, err := io.ReadFull(reader, body); err != nil {
			return nil, err
		}
		hash := sha256.Sum256(body)
		if hex.EncodeToString(hash[:]) != item.SHA256 {
			return nil, errors.New("手机工作台插件文件校验失败")
		}
		files[item.Path] = body
	}
	// Read through the gzip footer to verify its checksum.
	if n, err := reader.Read(make([]byte, 1)); n != 0 || err != io.EOF {
		return nil, errors.New("手机工作台插件包内容不完整或超出清单")
	}
	return &mobileUIPlugin{mobileUICandidate: candidate, files: files}, nil
}

func readMobileUIData(r io.Reader, limit int64) ([]byte, error) {
	body, err := io.ReadAll(io.LimitReader(r, limit+1))
	if err != nil || int64(len(body)) > limit {
		return nil, errors.New("手机工作台插件读取失败或超出大小限制")
	}
	return body, nil
}

// One atomically replaced cache file: the signed manifest envelope, a
// newline, and the gzip. Reverify it after every restart or host upgrade.
func (f mobileUIFeedClient) cached() *mobileUIPlugin {
	file, err := os.Open(f.cache)
	if err != nil {
		return nil
	}
	defer file.Close()
	data, err := readMobileUIData(file, mobileUIIndexLimit+mobileUIPackageLimit)
	if err != nil {
		return nil
	}
	header, payload, ok := bytes.Cut(data, []byte{'\n'})
	var reply mobilelink.UIManifestReply
	if !ok || len(header) > mobileUIIndexLimit || len(payload) > mobileUIPackageLimit || json.Unmarshal(header, &reply) != nil {
		return nil
	}
	candidate, ok := f.candidate(reply, f.bundled)
	if !ok {
		return nil
	}
	plugin, _ := candidate.unpack(payload)
	return plugin
}

func (f mobileUIFeedClient) get(ctx context.Context, name string, limit int64) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, f.base+name, nil)
	if err != nil {
		return nil, err
	}
	resp, err := f.client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("手机工作台插件源 HTTP %d", resp.StatusCode)
	}
	return readMobileUIData(resp.Body, limit)
}

func (f mobileUIFeedClient) update(ctx context.Context, installed string) (*mobileUIPlugin, error) {
	raw, err := f.get(ctx, "index.json", mobileUIIndexLimit)
	if err != nil {
		return nil, err
	}
	var index struct {
		Version  int
		Releases []mobilelink.UIManifestReply
	}
	if json.Unmarshal(raw, &index) != nil || index.Version != 1 || len(index.Releases) > 128 {
		return nil, errors.New("手机工作台插件索引无效")
	}
	var best mobileUICandidate
	for _, entry := range index.Releases {
		if candidate, ok := f.candidate(entry, installed); ok {
			best, installed = candidate, candidate.list.PluginVersion
		}
	}
	if best.digest == "" {
		return nil, nil
	}
	payload, err := f.get(ctx, best.digest+".gz", mobileUIPackageLimit)
	if err != nil {
		return nil, err
	}
	plugin, err := best.unpack(payload)
	if err != nil {
		return nil, err
	}
	header, err := json.Marshal(best.reply)
	if err != nil {
		return nil, err
	}
	if err := writePrivateBytes(f.cache, append(append(header, '\n'), payload...)); err != nil {
		return nil, err
	}
	return plugin, nil
}

// Connects share a check. A slow or offline source never holds the phone
// past the wait budget. A later connection can use the finished download.
func (u *mobileUIUpdates) selectPlugin(ctx, lifetime context.Context, feed mobileUIFeedClient, wait time.Duration) *mobileUIPlugin {
	u.mu.Lock()
	if !u.loaded {
		u.current = feed.cached()
		u.loaded = true
	}
	if u.checking == nil && !time.Now().Before(u.next) {
		u.checking = make(chan struct{})
		installed := feed.bundled
		if u.current != nil {
			installed = u.current.list.PluginVersion
		}
		go func() {
			check, cancel := context.WithTimeout(lifetime, 45*time.Second)
			defer cancel()
			next, err := feed.update(check, installed)
			if err != nil && check.Err() == nil {
				diagnostics.Log("warn", "mobile-ui", "手机工作台更新失败，保留原有界面："+err.Error())
			}
			u.mu.Lock()
			defer u.mu.Unlock()
			if next != nil {
				u.current = next
			}
			u.next = time.Now().Add(mobileUICheckInterval)
			if err != nil {
				u.next = time.Now().Add(time.Minute)
			}
			close(u.checking)
			u.checking = nil
		}()
	}
	done, current := u.checking, u.current
	u.mu.Unlock()
	if done != nil {
		select {
		case <-ctx.Done():
		case <-time.After(wait):
		case <-done:
			u.mu.Lock()
			current = u.current
			u.mu.Unlock()
		}
	}
	return current
}

func (s *Server) phoneUIPlugin(r *http.Request, manifest *mobilelink.UIManifest) *mobileUIPlugin {
	p := &s.phones
	p.mu.Lock()
	slot := p.matchPhoneLocked(r)
	if slot == nil {
		p.mu.Unlock()
		return nil
	}
	previous, room := slot.ui, slot.roomCtx
	p.mu.Unlock()
	if manifest == nil {
		return previous
	}
	if s.profile == "" || !mobileUIVersion.MatchString(manifest.PluginVersion) {
		return nil
	}
	feed := mobileUIFeedClient{
		base: mobileUIFeed, host: version.Version, bundled: manifest.PluginVersion,
		cache:  filepath.Join(s.profile, "mobile-ui", "workbench.pack"),
		client: hostMarketClient(), verify: catalog.VerifyChecksums,
	}
	next := p.uiUpdates.selectPlugin(r.Context(), s.lifetimeContext(), feed, mobileUIWait)
	p.mu.Lock()
	defer p.mu.Unlock()
	if slot.roomCtx != room {
		return nil
	}
	slot.ui = next
	return next
}
