package search

import (
	"bufio"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/Lee-xeo/Claude-Cage/internal/paths"
)

// Request is one search as Cage hands it to a provider: where, and the
// merged exclude rules.
type Request struct {
	Scope Scope
	// Roots are every shared project folder.
	Roots []string
	// Excludes are the common, project and call rules, validated.
	Excludes []string
}

// Provider runs searches. Results carry absolute paths on this computer.
type Provider interface {
	Content(ctx context.Context, request Request, query ContentQuery) (ContentResult, error)
	Find(ctx context.Context, request Request, query FindQuery) (FindResult, error)
}

// ErrMissing is returned, wrapped, when the bundled ripgrep is not there.
var ErrMissing = errors.New("the search program is missing")

// Runner is the built-in provider: the ripgrep bundled with Cage, run with
// fixed arguments. It searches every file, hidden ones too, leaves out
// binary contents, reads no .gitignore, .ignore or configuration file of
// its own, follows no link, and leaves out only what the exclude rules say.
type Runner struct {
	// Program finds the bundled ripgrep.
	Program func() (string, error)
	// Prepare, if set, adjusts the process before it starts, as giving it
	// the token that keeps it off the network and out of Cage's folder.
	Prepare func(*exec.Cmd)
	// Links finds links into other shared projects; nil searches none.
	Links *LinkFinder
}

// baseArgs are the same for every search.
func baseArgs(ignoreFile string) []string {
	return []string{"--no-config", "--no-ignore", "--hidden", "--color", "never", "--ignore-file", ignoreFile}
}

// targets are the paths given to ripgrep, relative to the project folder
// it runs in: the search path and the links found below it.
func (r *Runner) targets(request Request) []string {
	targets := []string{request.Scope.Rel}
	if targets[0] == "" {
		targets[0] = "."
	}
	if r.Links != nil {
		targets = append(targets, r.Links.Find(request.Scope, request.Roots, NewMatcher(request.Excludes), request.Excludes)...)
	}
	return targets
}

// ContentArgs are ripgrep's arguments for a content search, before the
// ignore file is known.
func ContentArgs(query ContentQuery, rel, ignoreFile string, targets []string) []string {
	args := baseArgs(ignoreFile)
	switch query.Output {
	case OutputFiles:
		args = append(args, "--files-with-matches", "--null")
	case OutputCount:
		args = append(args, "--count-matches", "--null")
	default:
		args = append(args, "--json")
		if query.Context > 0 {
			args = append(args, "--context", strconv.Itoa(query.Context))
		}
	}
	if query.IgnoreCase {
		args = append(args, "--ignore-case")
	}
	if query.FixedStrings {
		args = append(args, "--fixed-strings")
	}
	for _, glob := range query.Glob {
		args = append(args, "--glob", relativeGlob(glob, rel, false))
	}
	args = append(args, "--regexp", query.Pattern, "--")
	return append(args, targets...)
}

// FindArgs are ripgrep's arguments for a file search.
func FindArgs(query FindQuery, rel, ignoreFile string, targets []string) []string {
	args := append(baseArgs(ignoreFile), "--files", "--null", "--glob", relativeGlob(query.Pattern, rel, true), "--")
	return append(args, targets...)
}

// relativeGlob turns a glob written relative to the search path into one
// relative to the project folder ripgrep runs in. A glob without a slash
// matches a name at any depth, as in .gitignore; with anchored set, as for
// a file search, a glob is always relative to the search path, so *.json
// matches the top level only.
func relativeGlob(glob, rel string, anchored bool) string {
	glob = strings.TrimPrefix(glob, "./")
	if !anchored && !strings.Contains(strings.TrimSuffix(glob, "/"), "/") {
		return glob
	}
	glob = strings.TrimPrefix(glob, "/")
	if rel == "." || rel == "" {
		return "/" + glob
	}
	return "/" + escapeGlob(rel) + "/" + glob
}

func escapeGlob(text string) string {
	var b strings.Builder
	for _, r := range text {
		if strings.ContainsRune(`*?[]{}\`, r) {
			b.WriteByte('\\')
		}
		b.WriteRune(r)
	}
	return b.String()
}

// Content runs a content search.
func (r *Runner) Content(ctx context.Context, request Request, query ContentQuery) (ContentResult, error) {
	var result ContentResult
	err := r.run(ctx, request, func(ignoreFile string) []string {
		return ContentArgs(query, request.Scope.Rel, ignoreFile, r.targets(request))
	}, func(out io.Reader, stop func()) error {
		switch query.Output {
		case OutputFiles:
			files, truncated, err := readNulList(out, query.MaxResults, stop)
			result.Files, result.Truncated = absolute(request.Scope.Project, files), truncated
			return err
		case OutputCount:
			counts, truncated, err := readCounts(out, query.MaxResults, stop)
			for i := range counts {
				counts[i].Path = absolutePath(request.Scope.Project, counts[i].Path)
			}
			result.Counts, result.Truncated = counts, truncated
			return err
		}
		lines, truncated, err := readJSON(out, query.MaxResults, stop)
		for i := range lines {
			lines[i].Path = absolutePath(request.Scope.Project, lines[i].Path)
		}
		result.Matches, result.Truncated = lines, truncated
		return err
	})
	if err != nil {
		return ContentResult{}, err
	}
	sortContent(&result)
	return result, nil
}

// Find runs a file search.
func (r *Runner) Find(ctx context.Context, request Request, query FindQuery) (FindResult, error) {
	var result FindResult
	err := r.run(ctx, request, func(ignoreFile string) []string {
		return FindArgs(query, request.Scope.Rel, ignoreFile, r.targets(request))
	}, func(out io.Reader, stop func()) error {
		files, truncated, err := readNulList(out, query.MaxResults, stop)
		result.Files, result.Truncated = absolute(request.Scope.Project, files), truncated
		return err
	})
	if err != nil {
		return FindResult{}, err
	}
	slices.Sort(result.Files)
	if result.Files == nil {
		result.Files = []string{}
	}
	return result, nil
}

// run starts ripgrep in the project folder with the rules in a file of
// their own, gives its output to read, and ends it early when read calls
// stop. Exit status 1 is "nothing found".
func (r *Runner) run(ctx context.Context, request Request, args func(ignoreFile string) []string, read func(io.Reader, func()) error) error {
	if r.Program == nil {
		return ErrMissing
	}
	program, err := r.Program()
	if err != nil {
		return err
	}
	ignore, err := os.CreateTemp("", "search-exclude-*.txt")
	if err != nil {
		return err
	}
	defer os.Remove(ignore.Name())
	_, err = ignore.WriteString(strings.Join(request.Excludes, "\n") + "\n")
	if closeErr := ignore.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	cmd := exec.CommandContext(ctx, program, args(ignore.Name())...)
	cmd.Dir = request.Scope.Project
	// Only what ripgrep needs: no configuration file can be named.
	cmd.Env = slices.DeleteFunc(os.Environ(), func(entry string) bool {
		return strings.HasPrefix(strings.ToUpper(entry), "RIPGREP_CONFIG_PATH=")
	})
	hideWindow(cmd)
	if r.Prepare != nil {
		r.Prepare(cmd)
	}
	var stderr limitedBuffer
	cmd.Stderr = &stderr
	out, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("%w: %v", ErrMissing, err)
	}
	stopped := false
	readErr := read(out, func() { stopped = true; cancel() })
	// Drain what is left so the program is not stuck writing.
	_, _ = io.Copy(io.Discard, out)
	waitErr := cmd.Wait()
	if readErr != nil && !stopped {
		return readErr
	}
	if stopped || waitErr == nil {
		return nil
	}
	var exit *exec.ExitError
	if errors.As(waitErr, &exit) && exit.ExitCode() == 1 {
		return nil
	}
	if ctx.Err() != nil && !stopped {
		return ctx.Err()
	}
	if message := firstLines(stderr.String(), 3); message != "" {
		return errors.New(message)
	}
	return waitErr
}

type limitedBuffer struct{ bytes.Buffer }

func (b *limitedBuffer) Write(p []byte) (int, error) {
	if room := 4096 - b.Len(); room > 0 {
		b.Buffer.Write(p[:min(room, len(p))])
	}
	return len(p), nil
}

func firstLines(text string, n int) string {
	lines := strings.Split(strings.TrimSpace(text), "\n")
	return strings.TrimSpace(strings.Join(lines[:min(n, len(lines))], "\n"))
}

// absolutePath is a path ripgrep printed, relative to the project folder,
// as an absolute path on this computer.
func absolutePath(project, printed string) string {
	return paths.Join(project, relSlash(printed))
}

func absolute(project string, printed []string) []string {
	out := make([]string, 0, len(printed))
	for _, p := range printed {
		out = append(out, absolutePath(project, p))
	}
	return out
}

func readNulList(out io.Reader, limit int, stop func()) ([]string, bool, error) {
	reader := bufio.NewReader(out)
	var list []string
	for {
		entry, err := reader.ReadString(0)
		if entry = strings.TrimSuffix(entry, "\x00"); entry != "" {
			if len(list) >= limit {
				stop()
				return list, true, nil
			}
			list = append(list, entry)
		}
		if err == io.EOF {
			return list, false, nil
		}
		if err != nil {
			return list, false, err
		}
	}
}

func readCounts(out io.Reader, limit int, stop func()) ([]Count, bool, error) {
	reader := bufio.NewReader(out)
	var counts []Count
	for {
		line, err := reader.ReadString('\n')
		if path, number, ok := strings.Cut(strings.TrimSuffix(line, "\n"), "\x00"); ok {
			if len(counts) >= limit {
				stop()
				return counts, true, nil
			}
			n, _ := strconv.Atoi(strings.TrimPrefix(number, ":"))
			counts = append(counts, Count{Path: path, Count: n})
		}
		if err == io.EOF {
			return counts, false, nil
		}
		if err != nil {
			return counts, false, err
		}
	}
}

// rgText is how ripgrep's JSON output carries text: UTF-8 as text, other
// bytes in base64.
type rgText struct {
	Text  *string `json:"text"`
	Bytes *string `json:"bytes"`
}

func (t rgText) String() string {
	if t.Text != nil {
		return *t.Text
	}
	if t.Bytes != nil {
		if raw, err := base64.StdEncoding.DecodeString(*t.Bytes); err == nil {
			return strings.ToValidUTF8(string(raw), "�")
		}
	}
	return ""
}

type rgEvent struct {
	Type string `json:"type"`
	Data struct {
		Path       rgText `json:"path"`
		Lines      rgText `json:"lines"`
		LineNumber int    `json:"line_number"`
	} `json:"data"`
}

// readJSON reads matching lines, and lines of context, until limit
// matching lines.
func readJSON(out io.Reader, limit int, stop func()) ([]Line, bool, error) {
	scanner := bufio.NewScanner(out)
	scanner.Buffer(make([]byte, 64<<10), 64<<20)
	var lines []Line
	matches := 0
	for scanner.Scan() {
		var event rgEvent
		if json.Unmarshal(scanner.Bytes(), &event) != nil {
			continue
		}
		if event.Type != "match" && event.Type != "context" {
			continue
		}
		if event.Type == "match" {
			if matches >= limit {
				stop()
				return lines, true, nil
			}
			matches++
		}
		lines = append(lines, Line{Path: event.Data.Path.String(), Line: event.Data.LineNumber,
			Text: clipLine(strings.TrimRight(event.Data.Lines.String(), "\r\n")), Context: event.Type == "context"})
	}
	return lines, false, scanner.Err()
}

func clipLine(text string) string {
	if len(text) <= maxLineText {
		return text
	}
	cut := maxLineText
	for cut > 0 && !utf8.RuneStart(text[cut]) {
		cut--
	}
	return text[:cut] + " [... line truncated ...]"
}

// sortContent puts results in path order, so the same search reads the
// same however ripgrep's threads ran.
func sortContent(result *ContentResult) {
	slices.SortStableFunc(result.Matches, func(a, b Line) int {
		if c := strings.Compare(a.Path, b.Path); c != 0 {
			return c
		}
		return a.Line - b.Line
	})
	result.Matches = slices.CompactFunc(result.Matches, func(a, b Line) bool { return a.Path == b.Path && a.Line == b.Line })
	slices.Sort(result.Files)
	slices.SortFunc(result.Counts, func(a, b Count) int { return strings.Compare(a.Path, b.Path) })
}
