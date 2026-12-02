package search

import (
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/Lee-xeo/Claude-Cage/internal/paths"
)

// ripgrep never follows a link (or, on Windows, a junction) inside what it
// searches, so a search cannot leave the project through one. Only a link
// into another shared project is searched, as an extra starting point that
// LinkFinder finds: one cloned project linking back to the main project's
// Assets, say. Missing a link only searches less, so the walk may stop
// early, skip excluded folders and be remembered for a while.
const (
	linkCacheFor   = time.Minute
	linkWalkLimit  = 300_000
	linkWalkTime   = 3 * time.Second
	linkMaxHops    = 3
	linkMaxResults = 64
)

// LinkFinder finds the links below a search path that lead into a shared
// project folder outside it.
type LinkFinder struct {
	// Now is the clock; nil is time.Now.
	Now func() time.Time

	mu    sync.Mutex
	cache map[string]linkCacheEntry
}

type linkCacheEntry struct {
	links []string
	at    time.Time
}

func (f *LinkFinder) now() time.Time {
	if f.Now != nil {
		return f.Now()
	}
	return time.Now()
}

// isLink reports whether an entry is a link ripgrep would not follow: a
// symbolic link anywhere, and on Windows also a junction or other name
// surrogate, which Go reports as irregular.
func isLink(mode fs.FileMode) bool {
	return mode&fs.ModeSymlink != 0 || mode&fs.ModeIrregular != 0
}

// Find returns the links below scope.Path, as slash paths relative to
// scope.Project, that lead into a shared folder of roots without leading
// back into scope.Path. Folders the rules leave out are not looked into.
func (f *LinkFinder) Find(scope Scope, roots []string, matcher *Matcher, rules []string) []string {
	if scope.File {
		return nil
	}
	key := scope.Path + "\x00" + strings.Join(rules, "\x00") + "\x00" + strings.Join(roots, "\x00")
	f.mu.Lock()
	if entry, ok := f.cache[key]; ok && f.now().Sub(entry.at) < linkCacheFor {
		f.mu.Unlock()
		return entry.links
	}
	f.mu.Unlock()

	realRoots := RealRoots(roots)
	walk := linkWalk{matcher: matcher, realRoots: realRoots, deadline: f.now().Add(linkWalkTime), now: f.now,
		seen: map[string]bool{paths.Fold(scope.Real): true}, inside: []string{scope.Real}}
	walk.dir(scope.Path, scope.Rel, 0)

	f.mu.Lock()
	if f.cache == nil {
		f.cache = map[string]linkCacheEntry{}
	}
	f.cache[key] = linkCacheEntry{links: walk.found, at: f.now()}
	f.mu.Unlock()
	return walk.found
}

type linkWalk struct {
	matcher   *Matcher
	realRoots []string
	deadline  time.Time
	now       func() time.Time
	entries   int
	found     []string
	// seen are the real folders already searched, so a loop of links ends.
	seen map[string]bool
	// inside are the real paths already searched as a whole.
	inside []string
}

func (w *linkWalk) stopped() bool {
	return w.entries >= linkWalkLimit || len(w.found) >= linkMaxResults || w.now().After(w.deadline)
}

// dir looks through the folder at path, which is rel below the project.
func (w *linkWalk) dir(path, rel string, hops int) {
	stack := []struct{ path, rel string }{{path, rel}}
	for len(stack) > 0 && !w.stopped() {
		top := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		entries, err := os.ReadDir(top.path)
		if err != nil {
			continue
		}
		for _, entry := range entries {
			w.entries++
			if w.stopped() {
				return
			}
			childPath := paths.Host(filepath.Join(top.path, entry.Name()))
			childRel := entry.Name()
			if top.rel != "." && top.rel != "" {
				childRel = top.rel + "/" + entry.Name()
			}
			mode := entry.Type()
			switch {
			case isLink(mode):
				w.link(childPath, childRel, hops)
			case mode.IsDir():
				if !w.matcher.Excluded(childRel, true) {
					stack = append(stack, struct{ path, rel string }{childPath, childRel})
				}
			}
		}
	}
}

// link takes a link at path (rel below the project) as an extra starting
// point when it leads into a shared folder not already searched.
func (w *linkWalk) link(path, rel string, hops int) {
	if w.matcher.Excluded(rel, true) {
		return
	}
	real, err := filepath.EvalSymlinks(path)
	if err != nil {
		return
	}
	real = paths.Host(real)
	if !InRoots(real, w.realRoots) {
		// Out of every shared folder: never searched.
		return
	}
	for _, inside := range w.inside {
		if _, ok := paths.In(real, inside); ok {
			// Already searched by another way.
			return
		}
	}
	info, err := os.Stat(path)
	if err != nil {
		return
	}
	w.found = append(w.found, rel)
	if !info.IsDir() {
		return
	}
	w.inside = append(w.inside, real)
	if hops+1 >= linkMaxHops || w.seen[paths.Fold(real)] {
		return
	}
	w.seen[paths.Fold(real)] = true
	// ripgrep follows the link it is given but none below it.
	w.dir(path, rel, hops+1)
}
