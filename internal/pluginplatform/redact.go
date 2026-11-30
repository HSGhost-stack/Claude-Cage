package pluginplatform

import (
	"io"
	"net/http"
	"sort"
	"strconv"
	"unicode/utf16"
	"unicode/utf8"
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
// value that contains another is replaced whole.
func Redactions(secrets []Secret) []Secret {
	var kept []Secret
	seen := map[string]bool{}
	for _, secret := range secrets {
		if len(secret.Value) < MinRedacted || seen[secret.Value] {
			continue
		}
		seen[secret.Value] = true
		kept = append(kept, secret)
	}
	sort.SliceStable(kept, func(i, j int) bool { return len(kept[i].Value) > len(kept[j].Value) })
	return kept
}

// A value is found however a provider wrote it. The matcher reads the text
// one written unit at a time and compares what the unit stands for with
// the value's bytes, so every way of writing it, and any mix of them, is
// caught:
//   - percent escapes %XX in either case, and + or %20 for a space (URLs,
//     query strings, forms);
//   - JSON string escapes: \uXXXX in either case (surrogate pairs too, as
//     writers that escape everything beyond ASCII do), \/ (as PHP writes),
//     and the other one-letter escapes.
// Plain bytes stand for themselves.

const (
	matchNone = iota
	matchFull
	matchPartial // the text ended while it still matched
)

// unitAt reads the written unit at text[i]: the bytes it stands for and its
// length. A unit cut off by the end of the text reports incomplete.
func unitAt(text []byte, i int) (decoded []byte, size int, incomplete bool) {
	switch text[i] {
	case '%':
		if i+3 > len(text) {
			if hexPrefix(text[i+1:]) {
				return nil, 0, true
			}
			return text[i : i+1], 1, false
		}
		if b, err := strconv.ParseUint(string(text[i+1:i+3]), 16, 8); err == nil {
			return []byte{byte(b)}, 3, false
		}
		return text[i : i+1], 1, false
	case '+':
		return []byte{' '}, 1, false
	case '\\':
		if i+2 > len(text) {
			return nil, 0, true
		}
		switch text[i+1] {
		case 'u':
			r, size, incomplete := jsonRune(text[i:])
			if incomplete {
				return nil, 0, true
			}
			if size > 0 {
				return utf8.AppendRune(nil, r), size, false
			}
		case '/', '\\', '"':
			return text[i+1 : i+2], 2, false
		case 'b':
			return []byte{'\b'}, 2, false
		case 'f':
			return []byte{'\f'}, 2, false
		case 'n':
			return []byte{'\n'}, 2, false
		case 'r':
			return []byte{'\r'}, 2, false
		case 't':
			return []byte{'\t'}, 2, false
		}
		return text[i : i+1], 1, false
	}
	return text[i : i+1], 1, false
}

func hexPrefix(text []byte) bool {
	for _, c := range text {
		if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f' || c >= 'A' && c <= 'F') {
			return false
		}
	}
	return true
}

// jsonRune reads \uXXXX, with a following low surrogate when it is a high
// one. size is 0 when it is not an escape.
func jsonRune(text []byte) (rune, int, bool) {
	if len(text) < 6 {
		return 0, 0, hexPrefix(text[2:])
	}
	first, err := strconv.ParseUint(string(text[2:6]), 16, 16)
	if err != nil {
		return 0, 0, false
	}
	r := rune(first)
	if utf16.IsSurrogate(r) && r < 0xdc00 {
		if len(text) < 12 {
			rest := text[6:]
			if len(rest) == 0 || rest[0] == '\\' && (len(rest) == 1 || rest[1] == 'u' && hexPrefix(rest[2:])) {
				return 0, 0, true
			}
			return r, 6, false
		}
		if text[6] == '\\' && text[7] == 'u' {
			if second, err := strconv.ParseUint(string(text[8:12]), 16, 16); err == nil {
				if pair := utf16.DecodeRune(r, rune(second)); pair != utf8.RuneError {
					return pair, 12, false
				}
			}
		}
	}
	return r, 6, false
}

// matchAt reports whether the value is written at text[i]: fully (with
// where it ends), partly up to the end of the text, or not at all.
func matchAt(text []byte, i int, value []byte) (int, int) {
	j := 0
	for j < len(value) {
		if i >= len(text) {
			return matchPartial, 0
		}
		decoded, size, incomplete := unitAt(text, i)
		if incomplete {
			return matchPartial, 0
		}
		// A +, % or \ stands for what it encodes, or for itself: a value may
		// hold "%41" or "\n" as written, and appear just so.
		if len(decoded) > len(value)-j || string(decoded) != string(value[j:j+len(decoded)]) {
			if c := text[i]; (c == '+' || c == '%' || c == '\\') && value[j] == c {
				decoded, size = text[i:i+1], 1
			} else {
				return matchNone, 0
			}
		}
		j += len(decoded)
		i += size
	}
	return matchFull, i
}

// redact replaces every value written in data. Unless final, it keeps back
// the tail from the first place a value may still be completing.
func redact(data []byte, secrets []Secret, final bool) (out, rest []byte) {
	if len(secrets) == 0 {
		return data, nil
	}
	values := make([][]byte, len(secrets))
	for k, secret := range secrets {
		values[k] = []byte(secret.Value)
	}
	var buf []byte
	written := 0
	for i := 0; i < len(data); {
		// The secrets are longest first: a shorter one that matches here is
		// taken only once no longer one could still be completing, so a value
		// that starts with another is never cut in two.
		matched, partial := false, false
		for k, value := range values {
			state, end := matchAt(data, i, value)
			if state == matchPartial {
				partial = true
				continue
			}
			if state == matchFull {
				if partial && !final {
					return append(buf, data[written:i]...), data[i:]
				}
				buf = append(append(buf, data[written:i]...), secrets[k].Placeholder...)
				i, written, matched = end, end, true
				break
			}
		}
		if matched {
			continue
		}
		if partial && !final {
			return append(buf, data[written:i]...), data[i:]
		}
		i++
	}
	return append(buf, data[written:]...), nil
}

// RedactString replaces every value in text, however it is written.
func RedactString(text string, secrets []Secret) string {
	return RedactPrepared(text, Redactions(secrets))
}

// RedactPrepared is RedactString for secrets Redactions already prepared.
func RedactPrepared(text string, secrets []Secret) string {
	if len(text) < MinRedacted || len(secrets) == 0 {
		return text
	}
	out, _ := redact([]byte(text), secrets, true)
	return string(out)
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
	out, rest := redact(r.pending, r.secrets, false)
	out = append([]byte(nil), out...)
	r.pending = append(r.pending[:0:0], rest...)
	if len(out) > 0 {
		if _, err := r.w.Write(out); err != nil {
			return 0, err
		}
	}
	return len(p), nil
}

// Flush writes what was held back; call it when the stream ends.
func (r *Redactor) Flush() error {
	out, _ := redact(r.pending, r.secrets, true)
	r.pending = nil
	if len(out) == 0 {
		return nil
	}
	_, err := r.w.Write(out)
	return err
}
