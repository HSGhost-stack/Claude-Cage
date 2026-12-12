package mobilelink

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/Lee-xeo/Claude-Cage/internal/appupdate/catalog"
)

// The phone's interface comes from the computer it connects to, so that a
// new Cage brings a new interface without a new phone app. The computer
// lists the files of its interface in a manifest signed with the release
// key; the phone checks the signature and each file's digest, keeps the
// files in a cache of that computer's own, and falls back to the interface
// the app was built with when any of it fails.

const (
	// UISourceHost and UISourceBundled say which interface a phone shows.
	UISourceHost    = "host"
	UISourceBundled = "bundled"

	uiManifestPath = "/api/mobile/ui/manifest"
	uiFilesPath    = "/api/mobile/ui/files/"
	uiMaxFiles     = 512
	uiMaxFile      = maxResponse
	uiMaxTotal     = 48 << 20
	uiFetchTime    = 90 * time.Second
)

// Reasons a phone shows its built-in interface.
const (
	UIReasonHostOld       = "host_old"       // the computer has no interface to give
	UIReasonUnsigned      = "unsigned"       // the computer's interface carries no signature
	UIReasonBadSignature  = "bad_signature"  // the signature is not the release key's
	UIReasonInvalid       = "invalid"        // the manifest is malformed
	UIReasonDownload      = "download"       // a file could not be fetched or did not match
	UIReasonStorage       = "storage"        // the phone could not keep the files
	UIReasonNotConfigured = "not_configured" // no cache folder was given
)

var uiAsset = regexp.MustCompile(`^assets/[A-Za-z0-9_][A-Za-z0-9_.-]{0,127}$`)
var uiDigest = regexp.MustCompile(`^[0-9a-f]{64}$`)

// UIManifest lists the files of a computer's phone interface.
type UIManifest struct {
	Target  string   `json:"target,omitempty"`
	Version int      `json:"version"`
	App     string   `json:"app"`
	Files   []UIFile `json:"files"`
	// Signed, independently versioned phone workbench. Older phone shells
	// ignore these fields, as the computer selects a compatible build.
	PluginVersion string `json:"pluginVersion,omitempty"`
	MinCage       string `json:"minCage,omitempty"`
}

// UIFile is one file of the interface.
type UIFile struct {
	Path   string `json:"path"`
	Size   int64  `json:"size"`
	SHA256 string `json:"sha256"`
}

// UIManifestReply is the body of GET /api/mobile/ui/manifest: the manifest
// exactly as it was signed, and its signature, both base64. Signature is
// empty for a build that had no release key.
type UIManifestReply struct {
	Manifest  string `json:"manifest"`
	Signature string `json:"signature,omitempty"`
}

// verifyUISignature checks the release key's signature; tests replace it.
var verifyUISignature = catalog.VerifyChecksums

// ParseUIManifest checks a manifest's shape: version 1, plain paths, the
// page among them, sizes and digests that can be checked.
func ParseUIManifest(raw []byte) (UIManifest, error) {
	return parseUIManifest(raw, "", "mobile.html")
}

// ParseDesktopUIManifest checks the signed target as well as the entry.
// A phone update can never be selected as the privileged desktop UI.
func ParseDesktopUIManifest(raw []byte) (UIManifest, error) {
	return parseUIManifest(raw, "desktop", "index.html")
}

func parseUIManifest(raw []byte, target, entry string) (UIManifest, error) {
	var m UIManifest
	if err := json.Unmarshal(raw, &m); err != nil || m.Target != target || m.Version != 1 || len(m.Files) == 0 || len(m.Files) > uiMaxFiles {
		return UIManifest{}, errors.New("invalid interface manifest")
	}
	seen := map[string]bool{}
	var total int64
	for _, f := range m.Files {
		valid := f.Path == entry || uiAsset.MatchString(f.Path) || (target == "desktop" && (f.Path == "cage.png" || f.Path == "cage.svg"))
		if !valid || strings.Contains(f.Path, "..") || seen[f.Path] || f.Size <= 0 || f.Size > uiMaxFile || !uiDigest.MatchString(f.SHA256) {
			return UIManifest{}, errors.New("invalid interface manifest")
		}
		seen[f.Path] = true
		total += f.Size
	}
	if !seen[entry] || total > uiMaxTotal {
		return UIManifest{}, errors.New("invalid interface manifest")
	}
	return m, nil
}

// PrepareHostUI fetches the computer's interface into cache and answers
// the folder to serve. On any failure it answers "" and the reason, and
// the caller serves its built-in interface. cache belongs to one computer.
func PrepareHostUI(ctx context.Context, client OperationClient, cache string) (string, string) {
	if cache == "" || !filepath.IsAbs(cache) {
		return "", UIReasonNotConfigured
	}
	ctx, cancel := context.WithTimeout(ctx, uiFetchTime)
	defer cancel()
	reply, err := client.Do(ctx, http.MethodGet, uiManifestPath, nil)
	if err != nil || reply.Status == http.StatusNotFound {
		return "", UIReasonHostOld
	}
	if reply.Status != http.StatusOK {
		return "", UIReasonHostOld
	}
	var envelope UIManifestReply
	if json.Unmarshal(reply.Body, &envelope) != nil {
		return "", UIReasonInvalid
	}
	raw, err := base64.StdEncoding.DecodeString(envelope.Manifest)
	if err != nil || len(raw) == 0 {
		return "", UIReasonInvalid
	}
	if envelope.Signature == "" {
		return "", UIReasonUnsigned
	}
	signature, err := base64.StdEncoding.DecodeString(envelope.Signature)
	if err != nil || verifyUISignature(raw, signature) != nil {
		return "", UIReasonBadSignature
	}
	manifest, err := ParseUIManifest(raw)
	if err != nil {
		return "", UIReasonInvalid
	}
	digest := sha256.Sum256(raw)
	name := hex.EncodeToString(digest[:])
	folder := filepath.Join(cache, "ui", name)
	if complete(folder) {
		prune(cache, name, manifest)
		return folder, ""
	}
	objects := filepath.Join(cache, "objects")
	if os.MkdirAll(objects, 0o700) != nil {
		return "", UIReasonStorage
	}
	for _, f := range manifest.Files {
		object := filepath.Join(objects, f.SHA256)
		if matches(object, f) {
			continue
		}
		reply, err := client.Do(ctx, http.MethodGet, uiFilesPath+f.Path, nil)
		if err != nil || reply.Status != http.StatusOK || int64(len(reply.Body)) != f.Size {
			return "", UIReasonDownload
		}
		got := sha256.Sum256(reply.Body)
		if hex.EncodeToString(got[:]) != f.SHA256 {
			return "", UIReasonDownload
		}
		if writeAtomic(object, reply.Body) != nil {
			return "", UIReasonStorage
		}
	}
	// The folder is assembled aside and renamed into place, so a folder
	// that exists is whole.
	staging := folder + ".tmp"
	_ = os.RemoveAll(staging)
	for _, f := range manifest.Files {
		data, err := os.ReadFile(filepath.Join(objects, f.SHA256))
		if err != nil {
			return "", UIReasonStorage
		}
		target := filepath.Join(staging, filepath.FromSlash(f.Path))
		if os.MkdirAll(filepath.Dir(target), 0o700) != nil || os.WriteFile(target, data, 0o600) != nil {
			return "", UIReasonStorage
		}
	}
	if os.WriteFile(filepath.Join(staging, ".complete"), raw, 0o600) != nil {
		return "", UIReasonStorage
	}
	_ = os.RemoveAll(folder)
	if os.MkdirAll(filepath.Dir(folder), 0o700) != nil || os.Rename(staging, folder) != nil {
		return "", UIReasonStorage
	}
	prune(cache, name, manifest)
	return folder, ""
}

func complete(folder string) bool {
	info, err := os.Stat(filepath.Join(folder, ".complete"))
	return err == nil && info.Mode().IsRegular()
}

func matches(path string, f UIFile) bool {
	data, err := os.ReadFile(path)
	if err != nil || int64(len(data)) != f.Size {
		return false
	}
	got := sha256.Sum256(data)
	return hex.EncodeToString(got[:]) == f.SHA256
}

func writeAtomic(path string, data []byte) error {
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// prune keeps only the current interface and the files it lists.
func prune(cache, current string, manifest UIManifest) {
	if entries, err := os.ReadDir(filepath.Join(cache, "ui")); err == nil {
		for _, entry := range entries {
			if entry.Name() != current {
				_ = os.RemoveAll(filepath.Join(cache, "ui", entry.Name()))
			}
		}
	}
	keep := map[string]bool{}
	for _, f := range manifest.Files {
		keep[f.SHA256] = true
	}
	if entries, err := os.ReadDir(filepath.Join(cache, "objects")); err == nil {
		for _, entry := range entries {
			if !keep[entry.Name()] {
				_ = os.Remove(filepath.Join(cache, "objects", entry.Name()))
			}
		}
	}
}
