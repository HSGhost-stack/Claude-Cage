// Package desktopreview is the shared format for the host and release tool.
// Only the release signer, never a plugin or the market index, grants hosts.
package desktopreview

import (
	"bytes"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"regexp"
	"slices"

	"github.com/Lee-xeo/Claude-Cage/internal/appupdate/catalog"
	"github.com/Lee-xeo/Claude-Cage/internal/hostbridge"
)

const MaxSize = 1 << 20
const Kind = "cage.desktop-review.v1"

type Grant struct {
	Plugin string   `json:"plugin"`
	App    string   `json:"app"`
	Digest string   `json:"digest"`
	Hosts  []string `json:"hosts"`
}

type Document struct {
	Kind     string  `json:"kind"`
	Revision uint64  `json:"revision"`
	Grants   []Grant `json:"grants"`
}

type Envelope struct {
	Manifest  []byte `json:"manifest"`
	Signature []byte `json:"signature"`
}

//go:embed builtin.json
var bundled []byte

func Builtin() Document {
	d, err := Parse(bundled)
	if err != nil {
		panic(err)
	}
	return d
}

var digest = regexp.MustCompile(`^[0-9a-f]{64}$`)
var hostname = regexp.MustCompile(`^([a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?\.)+[a-z]{2,63}$`)

// An empty grants array explicitly revokes all entries. A missing field,
// duplicate digest for an app, or invalid origin rejects the entire update.
func Parse(data []byte) (Document, error) {
	var d Document
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if len(data) > MaxSize || dec.Decode(&d) != nil || dec.Decode(new(any)) != io.EOF || d.Kind != Kind || d.Revision == 0 || d.Grants == nil {
		return Document{}, errors.New("桌面安装审核目录格式无效")
	}
	seen := map[[3]string]bool{}
	for i, g := range d.Grants {
		key := [3]string{g.Plugin, g.App, g.Digest}
		if seen[key] || !hostbridge.ValidPluginName(g.Plugin) || !hostbridge.ValidPluginName(g.App) || !digest.MatchString(g.Digest) || len(g.Hosts) == 0 || len(g.Hosts) > 32 {
			return Document{}, fmt.Errorf("桌面安装审核目录第 %d 条无效或重复", i+1)
		}
		seen[key] = true
		for n, h := range g.Hosts {
			if len(h) > 253 || !hostname.MatchString(h) || slices.Contains(g.Hosts[:n], h) {
				return Document{}, fmt.Errorf("桌面安装审核目录第 %d 条主机名无效或重复", i+1)
			}
		}
	}
	return d, nil
}

func Verify(data []byte) (Document, error) {
	var e Envelope
	if len(data) > MaxSize || json.Unmarshal(data, &e) != nil || catalog.VerifyChecksums(e.Manifest, e.Signature) != nil {
		return Document{}, errors.New("桌面安装审核目录签名无效")
	}
	return Parse(e.Manifest)
}

// Hosts never unions permissions across releases or apps in the same plugin.
func (d Document) Hosts(plugin, app, digest string) []string {
	for _, g := range d.Grants {
		if g.Plugin == plugin && g.App == app && g.Digest == digest {
			return g.Hosts
		}
	}
	return nil
}
