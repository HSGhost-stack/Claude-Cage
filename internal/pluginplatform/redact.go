package pluginplatform

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strings"
)

// MinRedacted is the shortest value redacted from output: shorter ones
// would replace ordinary text.
const MinRedacted = 8

// Secret pairs a value with the text shown in its place.
type Secret struct {
	Value       string
	Placeholder string
}

// Redactions keeps the secrets long enough to redact, longest first, so a
// value that contains another is replaced whole. Each value is also matched
// as it reads percent-encoded (in a query or a form, both ways of writing a
// space) and escaped inside a JSON string, the forms a provider echoes it in.
func Redactions(secrets []Secret) []Secret {
	var kept []Secret
	seen := map[string]bool{}
	for _, secret := range secrets {
		if len(secret.Value) < MinRedacted {
			continue
		}
		// JSON escapes a string with or without its HTML characters escaped.
		htmlEscaped, _ := json.Marshal(secret.Value)
		var plain bytes.Buffer
		encoder := json.NewEncoder(&plain)
		encoder.SetEscapeHTML(false)
		_ = encoder.Encode(secret.Value)
		plainEscaped := strings.TrimSuffix(plain.String(), "\n")
		forms := []string{secret.Value, url.QueryEscape(secret.Value), url.PathEscape(secret.Value),
			string(htmlEscaped[1 : len(htmlEscaped)-1]), plainEscaped[1 : len(plainEscaped)-1]}
		for _, form := range forms {
			if !seen[form] {
				seen[form] = true
				kept = append(kept, Secret{Value: form, Placeholder: secret.Placeholder})
			}
		}
	}
	sort.SliceStable(kept, func(i, j int) bool { return len(kept[i].Value) > len(kept[j].Value) })
	return kept
}

// RedactString replaces every value in text, in each of the forms of
// Redactions.
func RedactString(text string, secrets []Secret) string {
	return RedactPrepared(text, Redactions(secrets))
}

// RedactPrepared is RedactString for secrets Redactions already prepared.
func RedactPrepared(text string, secrets []Secret) string {
	for _, secret := range secrets {
		if len(secret.Value) >= MinRedacted && strings.Contains(text, secret.Value) {
			text = strings.ReplaceAll(text, secret.Value, secret.Placeholder)
		}
	}
	return text
}

// RedactHeaders replaces every value in the header values.
func RedactHeaders(header http.Header, secrets []Secret) {
	secrets = Redactions(secrets)
	for name, values := range header {
		for i, value := range values {
			values[i] = RedactPrepared(value, secrets)
		}
		header[name] = values
	}
}

// Redactor writes what is written to it with the secrets replaced, even
// when a value is split across writes. It holds back only a tail that could
// still become a value, so a stream whose chunks end otherwise (as
// Server-Sent Events end with a blank line) is passed on without delay.
type Redactor struct {
	w       io.Writer
	secrets []Secret
	pending []byte
}

// NewRedactor redacts what goes to w.
func NewRedactor(w io.Writer, secrets []Secret) *Redactor {
	return &Redactor{w: w, secrets: Redactions(secrets)}
}

func (r *Redactor) Write(p []byte) (int, error) {
	if len(r.secrets) == 0 {
		return r.w.Write(p)
	}
	r.pending = append(r.pending, p...)
	out, rest := r.process(r.pending, false)
	r.pending = append(r.pending[:0], rest...)
	if len(out) > 0 {
		if _, err := r.w.Write(out); err != nil {
			return 0, err
		}
	}
	return len(p), nil
}

// Flush writes what was held back; call it when the stream ends.
func (r *Redactor) Flush() error {
	out, _ := r.process(r.pending, true)
	r.pending = r.pending[:0]
	if len(out) == 0 {
		return nil
	}
	_, err := r.w.Write(out)
	return err
}

// process replaces every whole value in data and returns what can be
// written, and the tail kept for later unless final.
func (r *Redactor) process(data []byte, final bool) (out, rest []byte) {
	var buf bytes.Buffer
	for len(data) > 0 {
		at, which := -1, -1
		for i, secret := range r.secrets {
			if index := bytes.Index(data, []byte(secret.Value)); index >= 0 && (at < 0 || index < at) {
				at, which = index, i
			}
		}
		if at < 0 {
			break
		}
		buf.Write(data[:at])
		buf.WriteString(r.secrets[which].Placeholder)
		data = data[at+len(r.secrets[which].Value):]
	}
	if final {
		buf.Write(data)
		return buf.Bytes(), nil
	}
	hold := 0
	for _, secret := range r.secrets {
		if n := partialSuffix(data, []byte(secret.Value)); n > hold {
			hold = n
		}
	}
	buf.Write(data[:len(data)-hold])
	return buf.Bytes(), data[len(data)-hold:]
}

// partialSuffix is the length of the longest end of data that is the start
// of value, shorter than value itself.
func partialSuffix(data, value []byte) int {
	longest := min(len(data), len(value)-1)
	for n := longest; n > 0; n-- {
		if bytes.Equal(data[len(data)-n:], value[:n]) {
			return n
		}
	}
	return 0
}
