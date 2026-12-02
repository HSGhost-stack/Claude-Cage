package search

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/Lee-xeo/Claude-Cage/internal/paths"
)

// Scope is where one search looks: a path inside a shared project folder.
// Paths are this computer's, spelled with / (paths.Host).
type Scope struct {
	// Project is the shared folder the path was named under.
	Project string
	// Path is the folder or file searched, as named (links not resolved).
	Path string
	// Rel is Path relative to Project, "." for the folder itself.
	Rel string
	// File says Path is a file.
	File bool
	// Real is Path with its links resolved.
	Real string
}

// ErrOutside is returned, wrapped, for a path that is not inside a shared
// project folder, as named or once its links are resolved.
var ErrOutside = errors.New("the path is not inside a shared project folder")

// Resolve finds the shared folder of roots that holds path and checks that
// path, with its links resolved, is still inside one of them: a link may
// lead from one shared project into another, never out of them all.
func Resolve(path string, roots []string) (Scope, error) {
	if path == "" {
		return Scope{}, errors.New("no path to search")
	}
	path = paths.Host(filepath.Clean(path))
	if !paths.IsAbs(path) {
		return Scope{}, fmt.Errorf("path must be absolute: %s", path)
	}
	project, rel := "", ""
	for _, root := range roots {
		root = paths.Host(filepath.Clean(root))
		if r, ok := paths.In(path, root); ok && len(root) > len(project) {
			project, rel = root, r
		}
	}
	if project == "" {
		return Scope{}, fmt.Errorf("%w: %s", ErrOutside, path)
	}
	real, err := filepath.EvalSymlinks(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return Scope{}, fmt.Errorf("the path does not exist: %s", path)
		}
		return Scope{}, err
	}
	real = paths.Host(real)
	if !InRoots(real, RealRoots(roots)) {
		return Scope{}, fmt.Errorf("%w once its links are followed: %s", ErrOutside, path)
	}
	info, err := os.Stat(path)
	if err != nil {
		return Scope{}, err
	}
	return Scope{Project: project, Path: path, Rel: rel, File: !info.IsDir(), Real: real}, nil
}

// RealRoots are the shared folders with their links resolved; folders that
// cannot be resolved are left out.
func RealRoots(roots []string) []string {
	var out []string
	for _, root := range roots {
		if real, err := filepath.EvalSymlinks(root); err == nil {
			out = append(out, paths.Host(real))
		}
	}
	return out
}

// InRoots reports whether real, a path with its links resolved, is inside
// one of realRoots.
func InRoots(real string, realRoots []string) bool {
	for _, root := range realRoots {
		if _, ok := paths.In(real, root); ok {
			return true
		}
	}
	return false
}

// CheckPaths keeps the result paths that, with their links resolved, lie
// inside a shared folder, and counts the others. It is how Cage checks what
// a provider other than the built-in one returns. A relative path is taken
// against base.
func CheckPaths(found []string, base string, roots []string) (kept []string, dropped int) {
	realRoots := RealRoots(roots)
	for _, p := range found {
		host := paths.Host(p)
		if !paths.IsAbs(host) {
			host = paths.Join(paths.Host(base), host)
		}
		host = paths.Host(filepath.Clean(host))
		lexical := false
		for _, root := range roots {
			if _, ok := paths.In(host, paths.Host(filepath.Clean(root))); ok {
				lexical = true
				break
			}
		}
		real, err := filepath.EvalSymlinks(host)
		if !lexical || err != nil || !InRoots(paths.Host(real), realRoots) {
			dropped++
			continue
		}
		kept = append(kept, host)
	}
	return kept, dropped
}

// relSlash is rel made a slash path without a leading "./".
func relSlash(rel string) string {
	rel = strings.TrimPrefix(filepath.ToSlash(rel), "./")
	if rel == "" {
		return "."
	}
	return rel
}
