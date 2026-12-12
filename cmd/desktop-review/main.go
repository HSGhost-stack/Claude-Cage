// desktop-review prepares, checks and signs a complete desktop install
// catalog. Nothing is downloaded, run in the guest, committed or uploaded.
package main

import (
	"crypto/ecdsa"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"unicode/utf16"

	"github.com/Lee-xeo/Claude-Cage/internal/desktopreview"
	"github.com/Lee-xeo/Claude-Cage/internal/hostbridge"
	"github.com/Lee-xeo/Claude-Cage/internal/version"
)

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run() error {
	repo := flag.String("repo", "", "本地 cage-plugins 仓库")
	plugin := flag.String("plugin", "", "市场插件名")
	app := flag.String("app", "", "桌面应用 ID")
	hosts := flag.String("hosts", "", "经审核的精确主机名，用逗号分隔")
	sign := flag.String("sign", "", "要签名的完整目录草案文件")
	key := flag.String("key", "", "发行签名私钥 PEM 文件")
	flag.Parse()
	if *repo == "" || flag.NArg() != 0 {
		return errors.New("请用 -repo 指定插件仓库，-help 查看选项")
	}
	if _, err := os.Stat(filepath.Join(*repo, "index.json")); err != nil {
		return err
	}
	path := filepath.Join(*repo, "desktop-review", "index.json")
	doc := desktopreview.Builtin()
	if data, err := os.ReadFile(path); err == nil {
		prev, err := desktopreview.Verify(data)
		if err != nil {
			return err
		}
		if prev.Revision >= doc.Revision {
			doc = prev
		}
	} else if !os.IsNotExist(err) {
		return err
	}
	doc.Revision++
	if *sign != "" || *key != "" {
		if *sign == "" || *key == "" || *plugin != "" || *app != "" || *hosts != "" {
			return errors.New("签名时仅指定 -repo、-sign 和 -key")
		}
		raw, err := os.ReadFile(*sign)
		if err != nil {
			return err
		}
		next, err := desktopreview.Parse(raw)
		if err != nil {
			return err
		}
		if next.Revision != doc.Revision {
			return fmt.Errorf("请基于最新审核目录生成草案，预期版本 %d", doc.Revision)
		}
		keyData, err := os.ReadFile(*key)
		if err != nil {
			return err
		}
		data, err := signed(next, keyData)
		if err != nil {
			return err
		}
		if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
			return err
		}
		f, err := os.CreateTemp(filepath.Dir(path), "desktop-review-*")
		if err != nil {
			return err
		}
		defer os.Remove(f.Name())
		_, err = f.Write(data)
		if closeErr := f.Close(); err == nil {
			err = closeErr
		}
		if err != nil {
			return err
		}
		return os.Rename(f.Name(), path)
	}
	if *plugin != "" || *app != "" || *hosts != "" {
		g, err := reviewGrant(*repo, *plugin, *app, strings.Split(*hosts, ","))
		if err != nil {
			return err
		}
		doc.Grants = append(doc.Grants, g)
	}
	raw, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		return err
	}
	if _, err := desktopreview.Parse(raw); err != nil {
		return err
	}
	_, err = os.Stdout.Write(append(raw, '\n'))
	return err
}

func reviewGrant(repo, plugin, app string, hosts []string) (desktopreview.Grant, error) {
	var g desktopreview.Grant
	raw, err := os.ReadFile(filepath.Join(repo, "index.json"))
	if err != nil {
		return g, err
	}
	var index struct{ Plugins []hostbridge.MarketEntry }
	if err := json.Unmarshal(raw, &index); err != nil {
		return g, err
	}
	i := slices.IndexFunc(index.Plugins, func(p hostbridge.MarketEntry) bool { return p.Name == plugin })
	if i < 0 || !hostbridge.ValidPluginName(plugin) {
		return g, errors.New("未找到指定市场插件")
	}
	entry := index.Plugins[i]
	name := plugin + "-" + entry.Version + ".tar.gz"
	if !filepath.IsLocal(name) || strings.ContainsAny(name, "/\\") || entry.Archive != hostbridge.CommunityMarket.ArchivePrefix+name {
		return g, errors.New("市场归档路径无效")
	}
	f, err := os.Open(filepath.Join(repo, "dist", name))
	if err != nil {
		return g, err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, hostbridge.PluginArchiveLimit+1))
	if err != nil {
		return g, err
	}
	sum := sha256.Sum256(data)
	if hex.EncodeToString(sum[:]) != entry.SHA256 || int64(len(data)) != entry.Bytes {
		return g, errors.New("归档与市场摘要或大小不一致")
	}
	root, err := os.MkdirTemp("", "desktop-review-*")
	if err != nil {
		return g, err
	}
	defer os.RemoveAll(root)
	m, err := hostbridge.InstallArchive(data, plugin, root, version.Version)
	if err != nil {
		return g, err
	}
	if m.Version != entry.Version || m.Kind != hostbridge.KindGuest || m.Contributes == nil || !slices.ContainsFunc(m.Contributes.DesktopApps, func(a hostbridge.DesktopApp) bool { return a.ID == app }) {
		return g, errors.New("归档未提供指定版本的桌面应用")
	}
	digest, err := hostbridge.PluginDigest(filepath.Join(root, plugin), plugin)
	if err != nil {
		return g, err
	}
	return desktopreview.Grant{Plugin: plugin, App: app, Digest: digest, Hosts: hosts}, nil
}

// Match the Windows and workbench publishers. Editors can save a PEM
// with a BOM or fold its line breaks into spaces. Normalize in memory only.
func releasePEM(data []byte) *pem.Block {
	if b, _ := pem.Decode(data); b != nil {
		return b
	}
	text := string(data)
	if len(data) >= 2 && data[0] == 0xff && data[1] == 0xfe {
		if len(data)%2 != 0 {
			return nil
		}
		words := make([]uint16, 0, len(data)/2-1)
		for i := 2; i < len(data); i += 2 {
			words = append(words, uint16(data[i])|uint16(data[i+1])<<8)
		}
		text = string(utf16.Decode(words))
	}
	for _, kind := range []string{"EC PRIVATE KEY", "PRIVATE KEY"} {
		_, rest, ok := strings.Cut(text, "-----BEGIN "+kind+"-----")
		if !ok {
			continue
		}
		body, _, ok := strings.Cut(rest, "-----END "+kind+"-----")
		if !ok {
			return nil
		}
		der, err := base64.StdEncoding.DecodeString(strings.Join(strings.Fields(body), ""))
		if err != nil || len(der) == 0 {
			return nil
		}
		return &pem.Block{Type: kind, Bytes: der}
	}
	return nil
}

func signed(doc desktopreview.Document, keyData []byte) ([]byte, error) {
	b := releasePEM(keyData)
	if b == nil {
		return nil, errors.New("签名密钥格式无效")
	}
	k, err := x509.ParseECPrivateKey(b.Bytes)
	if err != nil {
		v, err := x509.ParsePKCS8PrivateKey(b.Bytes)
		var ok bool
		if k, ok = v.(*ecdsa.PrivateKey); err != nil || !ok {
			return nil, errors.New("需要 EC 签名密钥")
		}
	}
	raw, err := json.Marshal(doc)
	if err != nil {
		return nil, err
	}
	sum := sha256.Sum256(raw)
	sig, err := ecdsa.SignASN1(rand.Reader, k, sum[:])
	if err != nil {
		return nil, err
	}
	data, err := json.Marshal(desktopreview.Envelope{Manifest: raw, Signature: sig})
	if err != nil {
		return nil, err
	}
	data = append(data, '\n')
	if _, err := desktopreview.Verify(data); err != nil {
		return nil, err
	}
	return data, nil
}
