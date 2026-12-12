package workbench

import (
	"encoding/base64"
	"io/fs"
	"mime"
	"net/http"
	"path"
	"regexp"

	"github.com/Lee-xeo/Claude-Cage/internal/mobilelink"
)

// The phone's interface, served to a paired phone so that it shows the
// interface of this Cage rather than the one its app was built with. The
// build writes web/mobile-ui.json, the files the phone page loads with
// their digests (ui/scripts/mobile-ui-manifest.mjs), and, when it has the
// release key, web/mobile-ui.sig. The phone checks both before it uses any
// file (internal/mobilelink/hostui.go).

const (
	mobileUIManifestFile  = "web/mobile-ui.json"
	mobileUISignatureFile = "web/mobile-ui.sig"
)

var mobileUIFile = regexp.MustCompile(`^(?:mobile\.html|assets/[A-Za-z0-9_][A-Za-z0-9_.-]{0,127})$`)

func (s *Server) mobileUIRoutes(mux routeRegistrar) {
	mux.HandleFunc("GET /api/mobile/ui/manifest", s.mobileUIManifest)
	mux.HandleFunc("GET /api/mobile/ui/files/{path...}", s.mobileUIFileServe)
}

// mobileUIAssets is the interface this executable carries; tests replace it.
var mobileUIAssets fs.FS = assets

// mobileUIListed reads the manifest, checked as the phone checks it.
func mobileUIListed() ([]byte, mobilelink.UIManifest, bool) {
	raw, err := fs.ReadFile(mobileUIAssets, mobileUIManifestFile)
	if err != nil {
		return nil, mobilelink.UIManifest{}, false
	}
	manifest, err := mobilelink.ParseUIManifest(raw)
	if err != nil {
		return nil, mobilelink.UIManifest{}, false
	}
	return raw, manifest, true
}

// GET /api/mobile/ui/manifest answers the signed list of the interface's
// files, 404 when this build has none.
func (s *Server) mobileUIManifest(w http.ResponseWriter, r *http.Request) {
	raw, manifest, ok := mobileUIListed()
	if !ok {
		http.NotFound(w, r)
		return
	}
	if plugin := s.phoneUIPlugin(r, &manifest); plugin != nil {
		jsonReply(w, plugin.reply)
		return
	}
	reply := mobilelink.UIManifestReply{Manifest: base64.StdEncoding.EncodeToString(raw)}
	if signature, err := fs.ReadFile(mobileUIAssets, mobileUISignatureFile); err == nil && len(signature) > 0 {
		reply.Signature = base64.StdEncoding.EncodeToString(signature)
	}
	jsonReply(w, reply)
}

// GET /api/mobile/ui/files/{path} answers one file the manifest lists.
func (s *Server) mobileUIFileServe(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("path")
	if plugin := s.phoneUIPlugin(r, nil); plugin != nil {
		data, listed := plugin.files[name]
		if !listed {
			http.NotFound(w, r)
			return
		}
		serveMobileUIFile(w, name, data)
		return
	}
	_, manifest, ok := mobileUIListed()
	if !ok || !mobileUIFile.MatchString(name) {
		http.NotFound(w, r)
		return
	}
	listed := false
	for _, f := range manifest.Files {
		listed = listed || f.Path == name
	}
	if !listed {
		http.NotFound(w, r)
		return
	}
	data, err := fs.ReadFile(mobileUIAssets, path.Join("web", name))
	if err != nil {
		http.NotFound(w, r)
		return
	}
	serveMobileUIFile(w, name, data)
}

func serveMobileUIFile(w http.ResponseWriter, name string, data []byte) {
	kind := mime.TypeByExtension(path.Ext(name))
	if kind == "" {
		kind = "application/octet-stream"
	}
	w.Header().Set("Content-Type", kind)
	w.Header().Set("Cache-Control", "no-store")
	_, _ = w.Write(data)
}
