package workbench

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/Lee-xeo/Claude-Cage/internal/desktopreview"
	"github.com/Lee-xeo/Claude-Cage/internal/diagnostics"
	"github.com/Lee-xeo/Claude-Cage/internal/hostbridge"
)

// Only install/update tasks refresh this small snapshot. The workbench
// serializes these tasks, so simultaneous starts never race a cache write.
func (s *Server) desktopReview(ctx context.Context) desktopreview.Document {
	if s.profile == "" {
		return desktopreview.Builtin()
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	feed := strings.TrimSuffix(hostbridge.CommunityMarket.IndexURL, "index.json") + "desktop-review/index.json"
	client := hostMarketClient()
	defer client.CloseIdleConnections()
	doc, err := refreshDesktopReview(ctx, client, feed, filepath.Join(s.profile, "desktop-review", "index.json"))
	if err != nil {
		diagnostics.Log("warn", "desktop-review", fmt.Sprintf("桌面安装审核目录更新异常，使用第 %d 版：%v", doc.Revision, err))
	}
	return doc
}

// Every snapshot is complete. A newer snapshot can revoke a grant, so
// never union it with the bundle or roll back a verified cached revision.
func refreshDesktopReview(ctx context.Context, client *http.Client, url, cache string) (desktopreview.Document, error) {
	current := desktopreview.Builtin()
	if f, err := os.Open(cache); err == nil {
		raw, err := io.ReadAll(io.LimitReader(f, desktopreview.MaxSize+1))
		f.Close()
		if err == nil {
			if cached, err := desktopreview.Verify(raw); err == nil && cached.Revision > current.Revision {
				current = cached
			}
		}
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return current, err
	}
	resp, err := client.Do(req)
	if err != nil {
		return current, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return current, fmt.Errorf("审核目录 HTTP %d", resp.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, desktopreview.MaxSize+1))
	if err != nil {
		return current, err
	}
	next, err := desktopreview.Verify(data)
	if err != nil || next.Revision <= current.Revision {
		return current, err
	}
	return next, writePrivateBytes(cache, data)
}
