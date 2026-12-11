package hostbridge

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"

	"github.com/Lee-xeo/Claude-Cage/internal/accounts"
)

// DraftManifestFile is the neutral manifest filename authored inside extension
// drafts before the host workbench translates it into plugin.json.
const DraftManifestFile = "extension.json"

// DefaultDraftEngineRange is injected into translated plugin.json files when
// installing a neutral extension draft.
const DefaultDraftEngineRange = ">=0.2.0"

// DraftTarget values in neutral extension.json manifests.
const (
	DraftTargetWorkspace = "workspace"
	DraftTargetLocal     = "local"
)

// DraftManifest is the neutral manifest schema exposed to assistant-authored
// extensions. It carries no product or environment names; the host translates
// it into a standard Manifest during user-approved installation.
type DraftManifest struct {
	Name        string       `json:"name"`
	DisplayName string       `json:"displayName,omitempty"`
	Version     string       `json:"version"`
	Description string       `json:"description"`
	Icon        string       `json:"icon,omitempty"`
	Target      string       `json:"target"`
	Platforms   []string     `json:"platforms,omitempty"`
	Permissions []string     `json:"permissions"`
	Categories  []string     `json:"categories,omitempty"`
	Roles       []string     `json:"roles,omitempty"` // the accounts role only
	Contributes *Contributes `json:"contributes"`
}

// ParseDraftManifest strictly parses and validates a neutral extension.json.
func ParseDraftManifest(data []byte) (DraftManifest, error) {
	var draft DraftManifest
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&draft); err != nil {
		return DraftManifest{}, fmt.Errorf("invalid %s: %w", DraftManifestFile, err)
	}
	if decoder.More() {
		return DraftManifest{}, fmt.Errorf("invalid %s: trailing content", DraftManifestFile)
	}
	if !ValidPluginName(draft.Name) {
		return DraftManifest{}, fmt.Errorf("invalid extension name %q", draft.Name)
	}
	if draft.Target != DraftTargetWorkspace && draft.Target != DraftTargetLocal {
		return DraftManifest{}, fmt.Errorf("target must be %q or %q", DraftTargetWorkspace, DraftTargetLocal)
	}
	if draft.Contributes == nil {
		return DraftManifest{}, errors.New("contributes is required")
	}
	if len(draft.Contributes.URIHandlers) > 0 {
		return DraftManifest{}, errors.New("uriHandlers are not supported in drafts")
	}
	if len(draft.Contributes.MCPServers) == 0 && len(draft.Contributes.Views) == 0 {
		return DraftManifest{}, errors.New("contributes must declare at least one mcpServer or view")
	}
	if len(draft.Contributes.MCPServers) > 1 {
		return DraftManifest{}, errors.New("at most one MCP server is supported")
	}
	for _, role := range draft.Roles {
		if role != accounts.Role {
			return DraftManifest{}, fmt.Errorf("role %q is not supported in drafts", role)
		}
	}
	if draft.Target == DraftTargetWorkspace && len(draft.Platforms) > 0 {
		return DraftManifest{}, errors.New("platforms is only allowed when target is local")
	}
	return draft, nil
}

// TranslateDraftManifest converts a neutral DraftManifest into a standard
// Manifest and pretty-printed plugin.json bytes, validating the result against
// parseManifest so every existing manifest invariant is enforced.
//
// If overrideKind is non-empty ("guest" or "host"), it overrides draft.Target.
func TranslateDraftManifest(draft DraftManifest, overrideKind, minEngine string) (Manifest, []byte, error) {
	kind := KindGuest
	if draft.Target == DraftTargetLocal {
		kind = KindHost
	}
	if overrideKind != "" {
		if overrideKind != KindGuest && overrideKind != KindHost {
			return Manifest{}, nil, fmt.Errorf("unsupported plugin kind %q", overrideKind)
		}
		kind = overrideKind
	}
	if minEngine == "" {
		minEngine = DefaultDraftEngineRange
		// A draft never names an engine range; one that uses view presentation
		// gets the first version that reads it.
		for _, view := range draft.Contributes.Views {
			if view.Presentation != "" || view.Width != 0 || view.Height != 0 {
				minEngine = fmt.Sprintf(">=%d.%d.%d", floatingViewsSince[0], floatingViewsSince[1], floatingViewsSince[2])
				break
			}
		}
		// A forwarded service needs the first version that connects to one.
		for _, server := range draft.Contributes.MCPServers {
			if server.Proxy != nil {
				minEngine = fmt.Sprintf(">=%d.%d.%d", proxySince[0], proxySince[1], proxySince[2])
			}
			// Declared tools need the first version that reads them.
			if floor, ok := engineFloor(minEngine); server.Tools != nil && (!ok || slices.Compare(floor[:], declaredToolsSince[:]) < 0) {
				minEngine = fmt.Sprintf(">=%d.%d.%d", declaredToolsSince[0], declaredToolsSince[1], declaredToolsSince[2])
			}
		}
		// Accounts need the first version that keeps them.
		if floor, ok := engineFloor(minEngine); (len(draft.Contributes.Accounts) > 0 || len(draft.Roles) > 0) && (!ok || slices.Compare(floor[:], accountsSince[:]) < 0) {
			minEngine = fmt.Sprintf(">=%d.%d.%d", accountsSince[0], accountsSince[1], accountsSince[2])
		}
		// Fallback client files need the first version that reads them.
		for _, app := range draft.Contributes.Accounts {
			if floor, ok := engineFloor(minEngine); app.SearchClient != nil && len(app.SearchClient.MCPConfig.FallbackFiles) > 0 && (!ok || slices.Compare(floor[:], fallbackFilesSince[:]) < 0) {
				minEngine = fmt.Sprintf(">=%d.%d.%d", fallbackFilesSince[0], fallbackFilesSince[1], fallbackFilesSince[2])
			}
		}
		// Client declarations need the first version that reads them.
		if floor, ok := engineFloor(minEngine); len(draft.Contributes.Clients) > 0 && (!ok || slices.Compare(floor[:], clientsSince[:]) < 0) {
			minEngine = fmt.Sprintf(">=%d.%d.%d", clientsSince[0], clientsSince[1], clientsSince[2])
		}
		// What makes a declared application an agent of the workbench
		// needs the first version that reads it.
		agentTraits := slices.ContainsFunc(draft.Contributes.Clients, ClientDeclaration.usesAgentTraits) ||
			slices.ContainsFunc(draft.Contributes.Accounts, func(app AccountsApp) bool { return app.CLI != nil && len(app.CLI.Resume) > 0 })
		if floor, ok := engineFloor(minEngine); agentTraits && (!ok || slices.Compare(floor[:], agentTraitsSince[:]) < 0) {
			minEngine = fmt.Sprintf(">=%d.%d.%d", agentTraitsSince[0], agentTraitsSince[1], agentTraitsSince[2])
		}
		// The platform API needs the first version that serves it.
		if floor, ok := engineFloor(minEngine); draft.Contributes.Platform != nil && (!ok || slices.Compare(floor[:], platformSince[:]) < 0) {
			minEngine = fmt.Sprintf(">=%d.%d.%d", platformSince[0], platformSince[1], platformSince[2])
		}
	}
	platforms := draft.Platforms
	if kind == KindGuest {
		platforms = nil
	}
	perms := draft.Permissions
	if perms == nil {
		perms = []string{}
	}
	out := Manifest{
		Name:        draft.Name,
		DisplayName: draft.DisplayName,
		Version:     draft.Version,
		Description: draft.Description,
		Icon:        draft.Icon,
		Engines:     &Engines{Cage: minEngine},
		Kind:        kind,
		Platforms:   platforms,
		Permissions: perms,
		Categories:  draft.Categories,
		Roles:       draft.Roles,
		Contributes: draft.Contributes,
	}
	raw, err := json.MarshalIndent(out, "", "  ")
	if err != nil {
		return Manifest{}, nil, err
	}
	raw = append(raw, '\n')
	checked, err := parseManifest(raw)
	if err != nil {
		return Manifest{}, nil, err
	}
	return checked, raw, nil
}

var allowedViewExtensions = []string{
	".html", ".htm", ".js", ".mjs", ".css", ".json", ".txt",
	".svg", ".png", ".jpg", ".jpeg", ".gif", ".webp", ".ico",
	".woff", ".woff2", ".ttf", ".otf", ".wasm",
}

const maxDraftViewFileBytes = 20 << 20

// ValidateDraftDir performs host-side security and schema verification on an
// unpacked draft folder before installation. It rejects symlinks, oversized
// payloads, disallowed view extensions, invalid manifests, and name mismatches.
func ValidateDraftDir(dir, expectedName, overrideKind, minEngine string) (Manifest, []byte, error) {
	if !ValidPluginName(expectedName) {
		return Manifest{}, nil, errors.New("invalid plugin name")
	}
	info, err := os.Lstat(dir)
	if err != nil || info.Mode().Type() != os.ModeDir {
		return Manifest{}, nil, errors.New("draft directory is not a plain folder")
	}
	var total int64
	files := 0
	err = filepath.WalkDir(dir, func(current string, _ fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if current == dir {
			return nil
		}
		rel, err := filepath.Rel(dir, current)
		if err != nil {
			return err
		}
		relSlash := filepath.ToSlash(rel)
		if strings.Contains(relSlash, "\\") || slices.Contains(strings.Split(relSlash, "/"), "..") {
			return fmt.Errorf("unexpected path %q", relSlash)
		}
		linfo, err := os.Lstat(current)
		if err != nil {
			return err
		}
		switch linfo.Mode().Type() {
		case os.ModeDir:
			return nil
		case 0:
			files++
			total += linfo.Size()
			if files > marketFileLimit || linfo.Size() < 0 || total > marketUnpackedLimit {
				return errors.New("draft exceeds file count or size limit")
			}
			return nil
		default:
			return fmt.Errorf("%s is not a plain file or folder", relSlash)
		}
	})
	if err != nil {
		return Manifest{}, nil, err
	}

	rawDraft, err := os.ReadFile(filepath.Join(dir, DraftManifestFile))
	if err != nil {
		return Manifest{}, nil, fmt.Errorf("missing %s: %w", DraftManifestFile, err)
	}
	draft, err := ParseDraftManifest(rawDraft)
	if err != nil {
		return Manifest{}, nil, err
	}
	if draft.Name != expectedName {
		return Manifest{}, nil, fmt.Errorf("draft name %q does not match %q", draft.Name, expectedName)
	}
	manifest, manifestBytes, err := TranslateDraftManifest(draft, overrideKind, minEngine)
	if err != nil {
		return Manifest{}, nil, err
	}
	// What a program on the user's computer offers is reviewed from its
	// declaration, never by running it first.
	if manifest.Kind == KindHost && len(manifest.serverCommand()) > 0 {
		if _, declared := manifest.DeclaredTools(); !declared {
			return Manifest{}, nil, ErrNoDeclaration
		}
	}

	// Verify view files on the host side too.
	for _, view := range manifest.Contributes.Views {
		entryPath := filepath.Join(dir, filepath.FromSlash(view.Entry))
		entryInfo, err := os.Lstat(entryPath)
		if err != nil || !entryInfo.Mode().IsRegular() {
			return Manifest{}, nil, fmt.Errorf("view %s entry %q is missing", view.ID, view.Entry)
		}
		viewDir := filepath.Dir(entryPath)
		err = filepath.WalkDir(viewDir, func(current string, _ fs.DirEntry, walkErr error) error {
			if walkErr != nil {
				return walkErr
			}
			linfo, err := os.Lstat(current)
			if err != nil {
				return err
			}
			if linfo.IsDir() {
				return nil
			}
			if !linfo.Mode().IsRegular() {
				return fmt.Errorf("view %s contains non-regular file", view.ID)
			}
			if linfo.Size() > maxDraftViewFileBytes {
				return fmt.Errorf("view %s file exceeds 20 MiB limit", view.ID)
			}
			ext := strings.ToLower(path.Ext(filepath.ToSlash(current)))
			if !slices.Contains(allowedViewExtensions, ext) {
				return fmt.Errorf("view %s contains disallowed file type %q", view.ID, ext)
			}
			return nil
		})
		if err != nil {
			return Manifest{}, nil, err
		}
	}

	return manifest, manifestBytes, nil
}
