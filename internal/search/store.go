package search

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sync"

	"github.com/Lee-xeo/Claude-Cage/internal/paths"
)

// StoreFile is where the exclude rules are kept, in Cage's own folder on
// this computer and never inside a project.
const StoreFile = "search-excludes.json"

// Store keeps the exclude rules added for each project. It lives with the
// rest of Cage's settings, so it survives a change of provider and goes
// wherever the rest of the profile goes, uninstallation included.
type Store struct {
	Path string
	mu   sync.Mutex
}

type storeFile struct {
	Version int `json:"version"`
	// Projects maps a project folder, as this computer spells it, to its
	// rules.
	Projects map[string]storeProject `json:"projects"`
}

type storeProject struct {
	Folder string   `json:"folder"`
	Rules  []string `json:"rules"`
}

func storeKey(project string) string { return paths.Fold(paths.Host(filepath.Clean(project))) }

func (s *Store) read() (storeFile, error) {
	file := storeFile{Version: 1, Projects: map[string]storeProject{}}
	data, err := os.ReadFile(s.Path)
	if errors.Is(err, os.ErrNotExist) {
		return file, nil
	}
	if err != nil {
		return file, err
	}
	if err := json.Unmarshal(data, &file); err != nil {
		return storeFile{Version: 1, Projects: map[string]storeProject{}}, fmt.Errorf("the saved exclude rules cannot be read: %w", err)
	}
	if file.Projects == nil {
		file.Projects = map[string]storeProject{}
	}
	return file, nil
}

func (s *Store) write(file storeFile) error {
	data, err := json.MarshalIndent(file, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(s.Path), 0o700); err != nil {
		return err
	}
	temporary, err := os.CreateTemp(filepath.Dir(s.Path), "."+filepath.Base(s.Path)+".")
	if err != nil {
		return err
	}
	name := temporary.Name()
	_, err = temporary.Write(append(data, '\n'))
	if closeErr := temporary.Close(); err == nil {
		err = closeErr
	}
	if err == nil {
		err = os.Rename(name, s.Path)
	}
	if err != nil {
		_ = os.Remove(name)
	}
	return err
}

// Rules returns the rules kept for project. A rule that no longer passes
// ValidateRule, as one written into the file by hand, is skipped, so the
// file can never widen a search.
func (s *Store) Rules(project string) ([]string, error) {
	if s == nil {
		return nil, nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	file, err := s.read()
	if err != nil {
		return nil, err
	}
	var out []string
	for _, rule := range file.Projects[storeKey(project)].Rules {
		if valid, err := ValidateRule(rule); err == nil && !slices.Contains(out, valid) {
			out = append(out, valid)
		}
	}
	return out, nil
}

// Add keeps rules for project and returns the project's rules after.
func (s *Store) Add(project string, rules []string) ([]string, error) {
	return s.change(project, func(current []string) ([]string, error) {
		for _, rule := range rules {
			if slices.Contains(CommonRules, rule) || slices.Contains(current, rule) {
				continue
			}
			current = append(current, rule)
		}
		if len(current) > MaxProjectRules {
			return nil, fmt.Errorf("a project can keep at most %d exclude rules", MaxProjectRules)
		}
		return current, nil
	})
}

// Remove takes rules away from project and returns the project's rules
// after. The common rules cannot be removed.
func (s *Store) Remove(project string, rules []string) ([]string, error) {
	for _, rule := range rules {
		if slices.Contains(CommonRules, rule) {
			return nil, fmt.Errorf("%q is one of the rules every project uses and cannot be removed", rule)
		}
	}
	return s.change(project, func(current []string) ([]string, error) {
		return slices.DeleteFunc(current, func(rule string) bool { return slices.Contains(rules, rule) }), nil
	})
}

func (s *Store) change(project string, apply func([]string) ([]string, error)) ([]string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	file, err := s.read()
	if err != nil {
		return nil, err
	}
	key := storeKey(project)
	entry := file.Projects[key]
	next, err := apply(slices.Clone(entry.Rules))
	if err != nil {
		return nil, err
	}
	if len(next) == 0 {
		delete(file.Projects, key)
	} else {
		file.Projects[key] = storeProject{Folder: paths.Host(filepath.Clean(project)), Rules: next}
	}
	if err := s.write(file); err != nil {
		return nil, err
	}
	return next, nil
}
