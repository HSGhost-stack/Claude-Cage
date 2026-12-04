package pluginplatform

import (
	"bytes"
	"fmt"
	"math/rand"
	"runtime"
	"strings"
	"testing"
	"time"
)

// The matcher as it was before round 6, one walk from each start: slow, and
// kept as the reference the fast one is checked against.

// matchAt reports whether the value is written at text[i]: fully, with the
// furthest place such a writing ends, and whether, the text ending, it may
// still be completing. Each +, % or \\ is read both ways, as what it
// encodes and as itself: a value may hold "%25" or "\\\\" as written and
// appear just so, or encoded. Unless final, a unit cut off by the end of the
// text may still complete.
func matchAt(text []byte, i int, value []byte, final bool) (full bool, end int, partial bool) {
	if c := text[i]; c != value[0] && c != '%' && c != '+' && c != '\\' {
		return false, 0, false
	}
	type state struct{ pos, j int }
	stack := []state{{i, 0}}
	// seen is made once a writing could be read two ways.
	var seen map[state]bool
	for len(stack) > 0 {
		st := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		if seen != nil {
			if seen[st] {
				continue
			}
			seen[st] = true
		}
		if st.j == len(value) {
			if !full || st.pos > end {
				full, end = true, st.pos
			}
			continue
		}
		if st.pos >= len(text) {
			partial = partial || !final
			continue
		}
		next := len(stack)
		if text[st.pos] == value[st.j] {
			stack = append(stack, state{st.pos + 1, st.j + 1})
		}
		decoded, size, incomplete := unitAt(text, st.pos)
		if incomplete {
			partial = partial || !final
		} else if size > 1 || decoded[0] != text[st.pos] {
			if len(decoded) <= len(value)-st.j && string(decoded) == string(value[st.j:st.j+len(decoded)]) {
				stack = append(stack, state{st.pos + size, st.j + len(decoded)})
			}
		}
		if len(stack)-next > 1 && seen == nil {
			seen = map[state]bool{}
		}
	}
	return full, end, partial
}

// referenceCover marks every byte inside some writing of some value, by the
// reference matcher: the union of every start's furthest writing.
func referenceCover(text []byte, secrets []Secret) []bool {
	covered := make([]bool, len(text))
	for _, secret := range secrets {
		for i := range text {
			if full, end, _ := matchAt(text, i, []byte(secret.Value), true); full {
				for x := i; x < end; x++ {
					covered[x] = true
				}
			}
		}
	}
	return covered
}

func engineCover(text []byte, secrets []Secret) []bool {
	state := newRedactState(secrets)
	scan(text, state.matchers, true)
	covered := make([]bool, len(text))
	for _, m := range state.matchers {
		for _, s := range m.found {
			for x := s.start; x < s.end; x++ {
				covered[x] = true
			}
		}
	}
	return covered
}

var round6Alphabet = []string{"a", "b", "%", "+", "\\", " ", "/", `"`, "u", "0", "2", "5", "4", "1", "c", "C", "F", "x", "你", "😀", "\n"}

func round6Random(r *rand.Rand, n int) string {
	var b strings.Builder
	for i := 0; i < n; i++ {
		b.WriteString(round6Alphabet[r.Intn(len(round6Alphabet))])
	}
	return b.String()
}

// round6Encode writes value in a random mix of the ways providers do.
func round6Encode(r *rand.Rand, value string) string {
	var b strings.Builder
	for _, c := range value {
		text := string(c)
		switch r.Intn(6) {
		case 0:
			for _, x := range []byte(text) {
				fmt.Fprintf(&b, "%%%02X", x)
			}
		case 1:
			if c == ' ' {
				text = "+"
			}
			b.WriteString(text)
		case 2:
			if c > 0xffff {
				c -= 0x10000
				fmt.Fprintf(&b, "\\u%04x\\u%04X", 0xd800+(c>>10), 0xdc00+(c&0x3ff))
			} else {
				fmt.Fprintf(&b, "\\u%04x", c)
			}
		case 3:
			switch c {
			case '\\', '"', '/':
				b.WriteString("\\" + text)
			case '\n':
				b.WriteString("\\n")
			default:
				b.WriteString(text)
			}
		default:
			b.WriteString(text)
		}
	}
	return b.String()
}

// Round 6, finding E: the fast matcher finds exactly the bytes the walk
// from every start finds, and a stream cut anywhere writes what one pass
// does.
func TestRound6MatcherAgreesWithReference(t *testing.T) {
	r := rand.New(rand.NewSource(6))
	for iter := 0; iter < 4000; iter++ {
		var secrets []Secret
		for k := 0; k < 1+r.Intn(3); k++ {
			secrets = append(secrets, Secret{Value: round6Random(r, 8+r.Intn(6)), Placeholder: fmt.Sprintf("[S%d]", k)})
		}
		secrets = Redactions(secrets)
		if len(secrets) == 0 {
			continue
		}
		var text strings.Builder
		for p := 0; p < 1+r.Intn(4); p++ {
			text.WriteString(round6Random(r, r.Intn(8)))
			value := secrets[r.Intn(len(secrets))].Value
			if r.Intn(3) == 0 {
				text.WriteString(round6Encode(r, value[:r.Intn(len(value))]))
			}
			text.WriteString(round6Encode(r, value))
		}
		data := []byte(text.String())
		want, got := referenceCover(data, secrets), engineCover(data, secrets)
		for x := range data {
			if want[x] != got[x] {
				t.Fatalf("byte %d of %q with %q: reference %v, matcher %v", x, data, secrets, want[x], got[x])
			}
		}
		one, _ := redact(data, secrets, true)
		var out bytes.Buffer
		w := NewRedactor(&out, secrets)
		for i := 0; i < len(data); {
			n := min(1+r.Intn(6), len(data)-i)
			_, _ = w.Write(data[i : i+n])
			i += n
		}
		_ = w.Flush()
		if !bytes.Equal(out.Bytes(), one) {
			t.Fatalf("%q with %q: stream %q, one pass %q", data, secrets, out.Bytes(), one)
		}
		for _, secret := range secrets {
			if bytes.Contains(one, []byte(secret.Value)) {
				t.Fatalf("%q left in %q", secret.Value, one)
			}
		}
	}
}

// Round 6, finding E: a value that repeats itself, or two that run into
// each other, are replaced as one run with one placeholder each, the
// stream keeps back no more than the longest writing still under way, and
// the work grows with the text, not with the text times the value.
func TestRound6RepeatsAreLinearAndHoldLittle(t *testing.T) {
	for _, c := range []struct{ text, secret, want string }{
		{strings.Repeat("a", 24), "aaaaaaaa", "[X]"},
		{"xxSECRET12SECRET12yy", "SECRET12", "xx[X]yy"},
		{strings.Repeat("%25", 20), strings.Repeat("%25", 5), "[X]"},
		{"x " + strings.Repeat("abcdefgh", 4) + " y", "abcdefgh", "x [X] y"},
	} {
		if got := RedactString(c.text, []Secret{{Value: c.secret, Placeholder: "[X]"}}); got != c.want {
			t.Errorf("%q: %q, want %q", c.text, got, c.want)
		}
	}
	// Held back: never more than the longest writing under way.
	for _, c := range []struct {
		secrets []Secret
		chunk   string
	}{
		{[]Secret{{Value: "tok_ABCDEFGH12", Placeholder: "[A]"}, {Value: "GH12tok_ABCDEF", Placeholder: "[B]"}}, "tok_ABCDEFGH12tok_ABCDEF"},
		{[]Secret{{Value: "aaaaaaaa", Placeholder: "[X]"}}, "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"},
	} {
		var out bytes.Buffer
		w := NewRedactor(&out, c.secrets)
		limit := 0
		for _, s := range c.secrets {
			limit = max(limit, len(s.Value))
		}
		for i := 0; i < 400; i++ {
			_, _ = w.Write([]byte(c.chunk))
			if len(w.pending) > limit {
				t.Fatalf("%q: %d bytes held back", c.chunk, len(w.pending))
			}
		}
		_ = w.Flush()
		if out.Len() > 64 {
			t.Fatalf("%q: output grew to %d bytes", c.chunk, out.Len())
		}
	}
	// Linear: a text eight times as long takes about eight times as long
	// (sixty-four if the matcher were quadratic). The time a machine takes is
	// not asserted, only how it grows: CI runners differ several times over
	// in speed, and the race detector slows this down about eight times.
	for name, c := range map[string]struct {
		unit, secret string
		n            int
	}{
		"pct25":     {"%25", strings.Repeat("%25", 300), 4000},
		"pct-mixed": {"%2525%", strings.Repeat("%25%", 200), 3000},
		"backslash": {`\\`, strings.Repeat(`\`, 600), 6000},
		"periodic":  {"a", strings.Repeat("a", 4000) + "b", 200000},
		"match":     {"ab", strings.Repeat("ab", 2000), 100000},
		"plus":      {"+", strings.Repeat("+ ", 500), 50000},
		"percent":   {"%", strings.Repeat("%", 400), 5000},
	} {
		secrets := Redactions([]Secret{{Value: c.secret, Placeholder: "[X]"}})
		// Streamed in chunks, as a response is, it comes out as the whole
		// text does.
		var out bytes.Buffer
		w := NewRedactor(&out, secrets)
		data := []byte(strings.Repeat(c.unit, c.n))
		for i := 0; i < len(data); i += 1024 {
			_, _ = w.Write(data[i:min(i+1024, len(data))])
		}
		_ = w.Flush()
		if whole := RedactPrepared(string(data), secrets); out.String() != whole {
			t.Errorf("%s: streamed %d bytes, whole %d bytes", name, out.Len(), len(whole))
		}
		took := func(k int) time.Duration {
			text := strings.Repeat(c.unit, k)
			best := time.Duration(1<<63 - 1)
			for i := 0; i < 3; i++ {
				runtime.GC()
				start := time.Now()
				RedactPrepared(text, secrets)
				best = min(best, time.Since(start))
			}
			return best
		}
		ratio := 0.0
		// Measured again once before failing: a busy runner can stall one
		// measurement.
		for attempt := 0; attempt < 2; attempt++ {
			small, large := took(c.n/8), took(c.n)
			ratio = float64(large) / float64(max(small, 500*time.Microsecond))
			t.Logf("%s: %d bytes %v, %d bytes %v, ratio %.1f", name, len(c.unit)*c.n/8, small, len(c.unit)*c.n, large, ratio)
			if ratio < 24 {
				break
			}
		}
		if ratio >= 24 {
			t.Errorf("%s: eight times the text took %.1f times as long", name, ratio)
		}
	}
}
