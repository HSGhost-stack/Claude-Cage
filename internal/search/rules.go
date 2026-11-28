package search

import (
	"errors"
	"fmt"
	"slices"
	"strings"

	gitignore "github.com/sabhiram/go-gitignore"
)

// CommonRules leave out, in every project, what is almost never searched
// for and is often most of the files: version-control data, package and
// engine caches, build output.
var CommonRules = []string{".git/", ".svn/", "node_modules/", "Library/", "Temp/", "obj/", "bin/"}

const (
	maxRuleLength = 200
	// MaxProjectRules bounds the rules kept for one project.
	MaxProjectRules = 200
	maxCallRules    = 50
)

// ValidateRule checks one exclude rule and returns it trimmed. Rules are
// .gitignore lines that can only leave things out: a negation (!) would
// take back what another rule left out, so it is refused, as are rules
// that point outside the project.
func ValidateRule(rule string) (string, error) {
	rule = strings.TrimSpace(rule)
	switch {
	case rule == "":
		return "", errors.New("an exclude rule is empty")
	case len(rule) > maxRuleLength:
		return "", fmt.Errorf("an exclude rule is longer than %d characters", maxRuleLength)
	case strings.ContainsFunc(rule, invisible):
		return "", errors.New("an exclude rule contains control characters")
	case strings.HasPrefix(rule, "!"):
		return "", fmt.Errorf("exclude rule %q starts with !: rules can only leave files out, never add them back", rule)
	case strings.HasPrefix(rule, "#"):
		return "", fmt.Errorf("exclude rule %q starts with #, which makes it a comment", rule)
	case strings.Contains(rule, `\`):
		return "", fmt.Errorf(`exclude rule %q contains \; write paths with /`, rule)
	case hasParent(rule):
		return "", fmt.Errorf("exclude rule %q contains ..; rules apply inside the project only", rule)
	case len(rule) >= 2 && rule[1] == ':' || strings.HasPrefix(rule, "//"):
		return "", fmt.Errorf("exclude rule %q is an absolute path; start it with / to anchor it at the project folder", rule)
	}
	return rule, nil
}

// ValidateRules checks rules for one call, dropping repeats.
func ValidateRules(rules []string) ([]string, error) {
	if len(rules) > maxCallRules {
		return nil, fmt.Errorf("at most %d exclude rules per call", maxCallRules)
	}
	var out []string
	for _, rule := range rules {
		valid, err := ValidateRule(rule)
		if err != nil {
			return nil, err
		}
		if !slices.Contains(out, valid) {
			out = append(out, valid)
		}
	}
	return out, nil
}

// Merge is the rules one search applies: the common ones, the project's,
// then the call's own, without repeats. Every list only leaves files out,
// so the merged list can only narrow a search.
func Merge(lists ...[]string) []string {
	var out []string
	for _, list := range lists {
		for _, rule := range list {
			if !slices.Contains(out, rule) {
				out = append(out, rule)
			}
		}
	}
	return out
}

// Matcher tells, on this side, which paths the rules leave out. It is used
// to skip folders while looking for links; ripgrep itself applies the rules
// to what it searches.
type Matcher struct{ ignore *gitignore.GitIgnore }

// NewMatcher compiles validated rules.
func NewMatcher(rules []string) *Matcher {
	return &Matcher{ignore: gitignore.CompileIgnoreLines(rules...)}
}

// Excluded reports whether rel, a slash path relative to the project
// folder, or any folder above it, is left out.
func (m *Matcher) Excluded(rel string, dir bool) bool {
	if m == nil || m.ignore == nil {
		return false
	}
	rel = strings.Trim(rel, "/")
	if rel == "" || rel == "." {
		return false
	}
	parts := strings.Split(rel, "/")
	for i := 1; i <= len(parts); i++ {
		prefix := strings.Join(parts[:i], "/")
		if i < len(parts) || dir {
			if m.ignore.MatchesPath(prefix + "/") {
				return true
			}
		}
		if m.ignore.MatchesPath(prefix) {
			return true
		}
	}
	return false
}
