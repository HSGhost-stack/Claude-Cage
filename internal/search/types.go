// Package search is the project search behind the search tools: the fixed
// contract every search provider follows, the exclude rules Cage keeps for
// it, the checks that keep a search inside the shared project folders, and
// the built-in provider, which runs the bundled ripgrep with fixed
// arguments.
//
// Everything the model sees (tool wording, parameter descriptions, error
// text) avoids the words hostbridge.CheckWording reserves.
package search

import (
	"errors"
	"fmt"
	"strings"
	"unicode"
)

// Tool names of the search role, as the model sees them on the tool server.
// Client adapters and the routing hook name them from here, never from a
// provider.
const (
	ToolContent  = "search_files"
	ToolFind     = "find_files"
	ToolExcludes = "search_excludes"
)

// Role is the manifest role a third-party plugin declares to offer itself
// as a search provider. Such a plugin implements ProviderToolContent and
// ProviderToolFind; those two are for Cage alone and never offered to the
// model directly.
const Role = "search"

// The tools a provider plugin implements. They take ContentQuery and
// FindQuery with Path an absolute path on this computer and Exclude the
// full, merged rule list, and return ContentResult and FindResult as
// structured content with absolute paths on this computer.
const (
	ProviderToolContent = "search_files"
	ProviderToolFind    = "find_files"
)

// Output modes of a content search.
const (
	OutputMatches = "matches"
	OutputFiles   = "files"
	OutputCount   = "count"
)

const (
	defaultMaxResults = 200
	maxMaxResults     = 2000
	maxContext        = 10
	maxPatternLength  = 1000
	maxGlobs          = 20
	maxGlobLength     = 200
	// maxLineText bounds one returned line, as minified files have lines of
	// megabytes.
	maxLineText = 500
)

// ContentQuery is a search of file contents: the tool's input.
type ContentQuery struct {
	Pattern      string   `json:"pattern" jsonschema:"regular expression to look for (Rust regex syntax); with fixed_strings the literal text"`
	Path         string   `json:"path,omitempty" jsonschema:"absolute folder or file to search; defaults to the current project folder"`
	Glob         []string `json:"glob,omitempty" jsonschema:"only search files matching these globs, such as *.cs or src/**/*.ts; a glob with a slash is relative to path"`
	IgnoreCase   bool     `json:"ignore_case,omitempty" jsonschema:"match without regard to letter case"`
	FixedStrings bool     `json:"fixed_strings,omitempty" jsonschema:"treat pattern as literal text, not a regular expression"`
	Context      int      `json:"context,omitempty" jsonschema:"lines of context to show before and after each match, at most 10"`
	Output       string   `json:"output,omitempty" jsonschema:"matches (default) for the matching lines, files for only the paths of matching files, count for the number of matches per file"`
	MaxResults   int      `json:"max_results,omitempty" jsonschema:"stop after this many matching lines or files; default 200, at most 2000"`
	Exclude      []string `json:"exclude,omitempty" jsonschema:"extra exclude rules for this call only, written like .gitignore lines, such as Logs/ or *.tmp"`
}

// FindQuery finds files by name: the tool's input.
type FindQuery struct {
	Pattern    string   `json:"pattern" jsonschema:"glob matched against paths below path: **/*.cs at any depth, *.json at the top level only, src/**/player*.json"`
	Path       string   `json:"path,omitempty" jsonschema:"absolute folder to look in; defaults to the current project folder"`
	MaxResults int      `json:"max_results,omitempty" jsonschema:"stop after this many files; default 200, at most 2000"`
	Exclude    []string `json:"exclude,omitempty" jsonschema:"extra exclude rules for this call only, written like .gitignore lines"`
}

// ExcludesQuery views or changes the exclude rules kept for a project.
type ExcludesQuery struct {
	Action string   `json:"action" jsonschema:"list, add or remove"`
	Path   string   `json:"path,omitempty" jsonschema:"a folder inside the project whose rules to view or change; defaults to the current project folder"`
	Rules  []string `json:"rules,omitempty" jsonschema:"for add and remove: rules written like .gitignore lines, such as Logs/, *.tmp or /Build/; a leading ! is not accepted"`
}

// Line is one matching line, or a line of context around one.
type Line struct {
	Path    string `json:"path"`
	Line    int    `json:"line"`
	Text    string `json:"text"`
	Context bool   `json:"context,omitempty"`
}

// Count is the number of matches in one file.
type Count struct {
	Path  string `json:"path"`
	Count int    `json:"count"`
}

// ContentResult is what a content search found. Exactly one of Matches,
// Files and Counts is used, by the query's output mode.
type ContentResult struct {
	Matches   []Line   `json:"matches,omitempty"`
	Files     []string `json:"files,omitempty"`
	Counts    []Count  `json:"counts,omitempty"`
	Truncated bool     `json:"truncated,omitempty"`
	Message   string   `json:"message,omitempty"`
}

// FindResult is what a file search found.
type FindResult struct {
	Files     []string `json:"files"`
	Truncated bool     `json:"truncated,omitempty"`
	Message   string   `json:"message,omitempty"`
}

// ExcludesResult is the rules in force for a project: Common for every
// project, Rules for this one.
type ExcludesResult struct {
	Project string   `json:"project"`
	Common  []string `json:"common"`
	Rules   []string `json:"rules"`
	Message string   `json:"message,omitempty"`
}

// Normalize checks the query and fills in the defaults.
func (q *ContentQuery) Normalize() error {
	if strings.TrimSpace(q.Pattern) == "" {
		return errors.New("pattern is empty")
	}
	if len(q.Pattern) > maxPatternLength {
		return fmt.Errorf("pattern is longer than %d characters", maxPatternLength)
	}
	if strings.ContainsFunc(q.Pattern, func(r rune) bool { return r == 0 }) {
		return errors.New("pattern contains a NUL character")
	}
	switch q.Output {
	case "":
		q.Output = OutputMatches
	case OutputMatches, OutputFiles, OutputCount:
	default:
		return errors.New("output must be matches, files or count")
	}
	if q.Context < 0 || q.Context > maxContext {
		return fmt.Errorf("context must be between 0 and %d", maxContext)
	}
	q.MaxResults = limitResults(q.MaxResults)
	globs, err := checkGlobs(q.Glob)
	if err != nil {
		return err
	}
	q.Glob = globs
	q.Exclude, err = ValidateRules(q.Exclude)
	return err
}

// Normalize checks the query and fills in the defaults.
func (q *FindQuery) Normalize() error {
	q.Pattern = strings.TrimSpace(q.Pattern)
	if q.Pattern == "" {
		return errors.New("pattern is empty")
	}
	if _, err := checkGlobs([]string{q.Pattern}); err != nil {
		return err
	}
	q.MaxResults = limitResults(q.MaxResults)
	var err error
	q.Exclude, err = ValidateRules(q.Exclude)
	return err
}

func limitResults(n int) int {
	if n <= 0 {
		return defaultMaxResults
	}
	return min(n, maxMaxResults)
}

func checkGlobs(globs []string) ([]string, error) {
	if len(globs) > maxGlobs {
		return nil, fmt.Errorf("at most %d globs", maxGlobs)
	}
	var out []string
	for _, glob := range globs {
		glob = strings.TrimSpace(glob)
		if glob == "" {
			continue
		}
		switch {
		case len(glob) > maxGlobLength:
			return nil, fmt.Errorf("glob is longer than %d characters", maxGlobLength)
		case strings.ContainsFunc(glob, invisible):
			return nil, errors.New("glob contains control characters")
		case strings.HasPrefix(glob, "!"):
			return nil, errors.New("a glob cannot start with !; use exclude for what to leave out")
		case strings.Contains(glob, `\`):
			return nil, errors.New(`write globs with / and without \`)
		case hasParent(glob):
			return nil, errors.New("a glob cannot contain ..")
		}
		out = append(out, glob)
	}
	return out, nil
}

func invisible(r rune) bool {
	return unicode.IsControl(r) || unicode.Is(unicode.Cf, r)
}

func hasParent(text string) bool {
	for _, part := range strings.Split(text, "/") {
		if part == ".." {
			return true
		}
	}
	return false
}
