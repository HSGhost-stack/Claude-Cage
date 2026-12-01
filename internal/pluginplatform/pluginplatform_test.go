package pluginplatform

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestPatternsAcceptOnlyPublicNames(t *testing.T) {
	for _, good := range []string{"api.example.com", "*.fal.run", "**.fal.ai", "generativelanguage.googleapis.com", "user.github.io", "*.bbc.co.uk", "api.example.com:8443", "a-b.c.io"} {
		if _, ok := ParsePattern(good); !ok {
			t.Errorf("%s refused", good)
		}
	}
	for _, bad := range []string{"", "localhost", "example", "1.2.3.4", "10.1", "*.local", "a.localhost", "svc.internal", "API.example.com",
		"*.*.example.com", "*.googleapis.com", "***.example.com", "*.**.example.com", "example.com:0",
		// Public suffixes, ICANN and private, alone or as a wildcard's base.
		"*.co.uk", "**.co.uk", "co.uk", "*.github.io", "*.workers.dev", "**.com", "github.io", "example.com:65536", "example.com:08", "https://example.com", "a@b.com", "[::1]", "*.", "*.com.", "x.home.arpa", "-a.com"} {
		if _, ok := ParsePattern(bad); ok {
			t.Errorf("%s accepted", bad)
		}
	}
	if _, ok := ParsePatterns([]string{"a.com", "a.com"}, 4); ok {
		t.Error("a repeated pattern was accepted")
	}
	if _, ok := ParsePatterns(nil, 4); ok {
		t.Error("an empty list was accepted")
	}
}

func TestPatternMatchingAndCover(t *testing.T) {
	wild, _ := ParsePattern("*.example.com")
	deep, _ := ParsePattern("**.example.com")
	exact, _ := ParsePattern("api.example.com")
	port, _ := ParsePattern("api.example.com:8443")
	cases := []struct {
		p    Pattern
		host string
		port int
		want bool
	}{
		{wild, "a.example.com", 443, true}, {wild, "a.b.example.com", 443, false}, {wild, "example.com", 443, false},
		{deep, "a.example.com", 443, true}, {deep, "a.b.example.com", 443, true}, {deep, "example.com", 443, false},
		{wild, "badexample.com", 443, false}, {wild, "a.example.com", 80, false},
		{exact, "api.example.com", 443, true}, {exact, "API.example.com.", 443, true}, {exact, "x.api.example.com", 443, false},
		{port, "api.example.com", 443, false}, {port, "api.example.com", 8443, true},
	}
	for _, c := range cases {
		if got := c.p.Matches(c.host, c.port); got != c.want {
			t.Errorf("%s matches %s:%d = %v", c.p, c.host, c.port, got)
		}
	}
	deeper, _ := ParsePattern("*.x.example.com")
	apex, _ := ParsePattern("example.com")
	two, _ := ParsePattern("a.b.example.com")
	if !wild.Covers(exact) || wild.Covers(deeper) || wild.Covers(two) || !wild.Covers(wild) || wild.Covers(deep) || wild.Covers(apex) || exact.Covers(wild) || wild.Covers(port) {
		t.Fatal("one-label wildcard cover rules are wrong")
	}
	if !deep.Covers(exact) || !deep.Covers(two) || !deep.Covers(deeper) || !deep.Covers(wild) || !deep.Covers(deep) || deep.Covers(apex) {
		t.Fatal("any-depth wildcard cover rules are wrong")
	}
	if AllCovered([]Pattern{exact}, []Pattern{exact, deeper}) || !AllCovered([]Pattern{wild, apex}, []Pattern{exact, apex}) || AllCovered([]Pattern{wild}, []Pattern{deep}) {
		t.Fatal("AllCovered is wrong")
	}
}

func TestCheckURLRefusesWhatCouldReachTheComputer(t *testing.T) {
	for _, bad := range []string{"http://api.example.com/", "https://127.0.0.1/", "https://[::1]/", "https://localhost/", "https://u:p@api.example.com/",
		"https://api.example.com:0/", "ftp://api.example.com/", "https://printer.local/", "https://api.example.com/\n"} {
		if _, _, _, err := CheckURL(bad); err == nil {
			t.Errorf("%q accepted", bad)
		} else if AsError(err).Code != CodeURLNotAllowed {
			t.Errorf("%q: code %s", bad, AsError(err).Code)
		}
	}
	u, host, port, err := CheckURL("https://API.Example.com:8443/v1/x?y=1#frag")
	if err != nil || host != "api.example.com" || port != 8443 || u.Fragment != "" || u.RawQuery != "y=1" {
		t.Fatalf("%v %s %d %v", u, host, port, err)
	}
}

func TestInjectRules(t *testing.T) {
	for _, bad := range []Inject{{Type: "header", Name: "Host"}, {Type: "header", Name: "Proxy-Authorization"}, {Type: "header", Name: "Bad Name"},
		{Type: "header", Name: "X", Prefix: "a\nb"}, {Type: "query"}, {Type: "json"}, {Type: "cookie", Name: "a"}, {Type: "query", Name: "k", Prefix: "x"}} {
		if bad.Check() == nil {
			t.Errorf("%+v accepted", bad)
		}
	}
	req := httptest.NewRequest("POST", "https://api.example.com/v1?key=old&a=1&b=2", nil)
	req.Header.Set("Authorization", "plugin's own")
	if err := (Inject{Type: "header", Name: "Authorization", Prefix: "Key "}).Apply(req, "s3cret-value"); err != nil || req.Header.Get("Authorization") != "Key s3cret-value" {
		t.Fatalf("header: %v %q", err, req.Header.Get("Authorization"))
	}
	if err := (Inject{Type: "query", Name: "key"}).Apply(req, "v a&l"); err != nil || req.URL.RawQuery != "a=1&b=2&key=v+a%26l" {
		t.Fatalf("query: %v %q", err, req.URL.RawQuery)
	}
	req = httptest.NewRequest("POST", "https://api.example.com/", strings.NewReader(`{"prompt":"hi","n":12345678901234567890,"api_key":"plugin"}`))
	if err := (Inject{Type: "json", Field: "api_key"}).Apply(req, "s3cret"); err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(req.Body)
	var got map[string]any
	decoder := json.NewDecoder(bytes.NewReader(body))
	decoder.UseNumber()
	if decoder.Decode(&got) != nil || got["api_key"] != "s3cret" || got["prompt"] != "hi" || got["n"].(json.Number).String() != "12345678901234567890" || req.ContentLength != int64(len(body)) {
		t.Fatalf("json body %s", body)
	}
	req = httptest.NewRequest("POST", "https://api.example.com/", strings.NewReader(`[1]`))
	if err := (Inject{Type: "json", Field: "k"}).Apply(req, "v"); err == nil {
		t.Fatal("a non-object body was accepted")
	}
}

func TestSendRequestEnvelope(t *testing.T) {
	encode := func(v any) string {
		data, _ := json.Marshal(v)
		return base64.RawURLEncoding.EncodeToString(data)
	}
	request, err := ParseSendRequest(encode(map[string]any{"credential": "fal-1", "method": "POST", "url": "https://fal.run/x",
		"headers": map[string]string{"Accept": "text/event-stream", "Authorization": "mine", "Host": "evil", "X-Plugin-Request": "x"}, "timeout": 60}))
	if err != nil {
		t.Fatal(err)
	}
	header := request.OutgoingHeaders(Inject{Type: "header", Name: "authorization"})
	for _, name := range []string{"Accept-Encoding", "Range", "If-Range"} {
		if !ForbiddenHeader(name) {
			t.Errorf("%s may be passed on", name)
		}
	}
	if header.Get("Accept") != "text/event-stream" || header.Get("Authorization") != "" || header.Get("Host") != "" || header.Get("X-Plugin-Request") != "" {
		t.Fatalf("headers %v", header)
	}
	for name, bad := range map[string]string{
		"empty":         "",
		"not base64":    "%%%",
		"unknown field": encode(map[string]any{"credential": "a", "method": "GET", "url": "https://a.com/", "extra": 1}),
		"connect":       encode(map[string]any{"credential": "a", "method": "CONNECT", "url": "https://a.com/"}),
		"bad id":        encode(map[string]any{"credential": "../x", "method": "GET", "url": "https://a.com/"}),
		"timeout":       encode(map[string]any{"credential": "a", "method": "GET", "url": "https://a.com/", "timeout": 99999}),
		"header value":  encode(map[string]any{"credential": "a", "method": "GET", "url": "https://a.com/", "headers": map[string]string{"A": "b\r\nc"}}),
	} {
		if _, err := ParseSendRequest(bad); err == nil {
			t.Errorf("%s accepted", name)
		}
	}
	out := ResponseHeaders(http.Header{"Set-Cookie": {"a"}, "Content-Type": {"text/event-stream"}, "X-Plugin-Error": {"x"}, "Connection": {"close"}})
	if len(out) != 1 || out.Get("Content-Type") == "" {
		t.Fatalf("response headers %v", out)
	}
}

func TestRedactorAcrossWritesWithoutDelayingEvents(t *testing.T) {
	secrets := []Secret{{Value: "sk-ABCDEFGH12345", Placeholder: "[secret:p/a]"}, {Value: "short", Placeholder: "[x]"}}
	var out bytes.Buffer
	r := NewRedactor(&out, secrets)
	chunks := []string{"data: key sk-ABC", "DEFGH12345 bad\n\n", "data: done\n\n", "tail sk-AB"}
	for _, chunk := range chunks {
		if _, err := r.Write([]byte(chunk)); err != nil {
			t.Fatal(err)
		}
		if chunk == "DEFGH12345 bad\n\n" && out.String() != "data: key [secret:p/a] bad\n\n" {
			t.Fatalf("an event was held back: %q", out.String())
		}
	}
	if strings.HasSuffix(out.String(), "sk-AB") {
		t.Fatal("a possible start of a value was written early")
	}
	if err := r.Flush(); err != nil {
		t.Fatal(err)
	}
	if want := "data: key [secret:p/a] bad\n\ndata: done\n\ntail sk-AB"; out.String() != want {
		t.Fatalf("got %q", out.String())
	}
	if RedactString("a short word sk-ABCDEFGH12345", secrets) != "a short word [secret:p/a]" {
		t.Fatal("RedactString")
	}
	// Echoed percent-encoded, as from a query, or escaped in JSON.
	odd := []Secret{{Value: "k/y+z=<&>\"1234", Placeholder: "[s]"}}
	for _, echoed := range []string{`?key=k%2Fy%2Bz%3D%3C%26%3E%221234`, `{"key":"k/y+z=\u003c\u0026\u003e\"1234"}`, `{"key":"k/y+z=<&>\"1234"}`, `/k%2Fy+z=%3C&%3E%221234`,
		// Lower-case escapes, an escaped slash.
		`?key=k%2fy%2bz%3d%3c%26%3e%221234`, `{"key":"k\/y+z=<&>\"1234"}`} {
		if got := RedactString(echoed, odd); strings.Contains(got, "1234") {
			t.Errorf("%s redacted to %s", echoed, got)
		}
	}
	// Beyond ASCII, as \u escapes, and a space written as %20 in a form.
	wide := []Secret{{Value: "клю ч-1234", Placeholder: "[w]"}}
	for _, echoed := range []string{`{"k":"\u043a\u043b\u044e \u0447-1234"}`, `k=%D0%BA%D0%BB%D1%8E%20%D1%87-1234`, `k=%d0%ba%d0%bb%d1%8e+%d1%87-1234`} {
		if got := RedactString(echoed, wide); strings.Contains(got, "1234") {
			t.Errorf("%s redacted to %s", echoed, got)
		}
	}
	var streamed bytes.Buffer
	r = NewRedactor(&streamed, odd)
	r.Write([]byte(`{"echo":"k%2Fy%2Bz%3D`))
	r.Write([]byte(`%3C%26%3E%221234"}`))
	r.Flush()
	if strings.Contains(streamed.String(), "1234") {
		t.Fatalf("streamed encoded echo %s", streamed.String())
	}
	header := http.Header{"X-Echo": {"Bearer sk-ABCDEFGH12345"}}
	RedactHeaders(header, secrets)
	if header.Get("X-Echo") != "Bearer [secret:p/a]" {
		t.Fatal("RedactHeaders")
	}
}

func TestErrorsCarryCodeAndStatus(t *testing.T) {
	w := httptest.NewRecorder()
	WriteError(w, Fail(CodeNodeOffline, "offline"))
	if w.Code != 503 || w.Header().Get(ErrorHeader) != CodeNodeOffline || !strings.Contains(w.Body.String(), `"code":"node_offline"`) {
		t.Fatalf("%d %v %s", w.Code, w.Header(), w.Body)
	}
	w = httptest.NewRecorder()
	WriteError(w, errors.New("dial unix /secret/path: refused"))
	if w.Code != 500 || strings.Contains(w.Body.String(), "/secret/path") {
		t.Fatal("an internal error leaked its text")
	}
	if p, id, ok := SplitHandle("agent-mesh/fal-1"); !ok || p != "agent-mesh" || id != "fal-1" {
		t.Fatal("SplitHandle")
	}
}

// Review round 3: every way of writing a value, and mixes of them, as the
// reviewer's probes wrote them.
func TestRedactionCatchesMixedEncodings(t *testing.T) {
	bs := "\x5c"
	secrets := []Secret{{Value: "ab/cd+ef==xyz", Placeholder: "[X]"}, {Value: "héllo-secret-1234", Placeholder: "[X]"}, {Value: "a b&c=d/e?f", Placeholder: "[X]"},
		{Value: "emoji-😀-secret", Placeholder: "[X]"}}
	for _, text := range []string{
		`{"t":"ab` + bs + `/cd+ef==xyz"}`,
		`{"t":"ab` + bs + `/cd` + bs + `u002Bef==xyz"}`,
		`{"t":"ab/cd` + bs + `u002bef` + bs + `u003d` + bs + `u003dxyz"}`,
		`{"t":"h` + bs + `u00e9llo-secret-1234"}`,
		`{"t":"h` + bs + `u00E9llo-secret-1234"}`,
		// \u escapes and \/ together, as PHP writes by default.
		`{"t":"ab` + bs + `/cd` + bs + `u002bef==xyz"}`,
		`x=a+b%26c%3dd%2fe%3ff`,
		`x=a%20b%26c%3dd%2fe%3ff`,
		`x=a%20b%26c%3Dd%2Fe%3Ff`,
		`x=a+b&c=d/e?f`,
		`ab%2Fcd%2Bef%3D%3Dxyz`,
		`{"t":"emoji-` + bs + `ud83d` + bs + `ude00-secret"}`,
		`emoji-%F0%9F%98%80-secret`,
	} {
		if got := RedactString(text, secrets); strings.Contains(got, "xyz") || strings.Contains(got, "1234") || strings.Contains(got, "e?f") || strings.Contains(got, "e%3") || strings.Contains(got, "-secret\"") && !strings.Contains(got, "[X]") {
			t.Errorf("%s redacted to %s", text, got)
		} else if !strings.Contains(got, "[X]") {
			t.Errorf("%s not redacted: %s", text, got)
		}
	}
	// Split across writes at every position, it is still found, and ordinary
	// text is not held back.
	value := "héllo-secret-1234"
	encoded := `{"t":"h` + bs + `u00E9llo-secret-1234"}`
	for cut := 1; cut < len(encoded); cut++ {
		var out bytes.Buffer
		r := NewRedactor(&out, []Secret{{Value: value, Placeholder: "[X]"}})
		r.Write([]byte(encoded[:cut]))
		r.Write([]byte(encoded[cut:]))
		r.Flush()
		if out.String() != `{"t":"[X]"}` {
			t.Fatalf("cut at %d: %s", cut, out.String())
		}
	}
	var out bytes.Buffer
	r := NewRedactor(&out, []Secret{{Value: value, Placeholder: "[X]"}})
	r.Write([]byte("data: hello there\n\n"))
	if out.String() != "data: hello there\n\n" {
		t.Fatalf("ordinary text was held back: %q", out.String())
	}
}

// Review round 4, findings B and C: a value holding an escape as written
// is found as written, and in a stream the longer of two values that start
// alike is never cut short.
func TestRedactionLiteralEscapesAndLongestFirst(t *testing.T) {
	bs := "\x5c"
	for _, c := range []struct{ value, text string }{
		{"pass%41word-123", "pw=pass%41word-123;"},
		{"pass%41word-123", "pw=pass%2541word-123;"},
		{"line" + bs + "nbreak-1234", `{"v":"line` + bs + bs + `nbreak-1234"}`},
		{"line" + bs + "nbreak-1234", "raw line" + bs + "nbreak-1234 end"},
		{"a+b+c+d+e+f", "q=a+b+c+d+e+f"},
	} {
		if got := RedactString(c.text, []Secret{{Value: c.value, Placeholder: "[X]"}}); !strings.Contains(got, "[X]") || strings.Contains(got, "123") && c.value != "a+b+c+d+e+f" {
			t.Errorf("%q in %q: %s", c.value, c.text, got)
		}
	}
	secrets := []Secret{{Value: "abcdefgh", Placeholder: "[S]"}, {Value: "abcdefghijkl", Placeholder: "[L]"}}
	if got := RedactString("x abcdefghijkl y", secrets); got != "x [L] y" {
		t.Fatalf("one shot: %s", got)
	}
	text := "x abcdefghijkl y"
	for cut := 1; cut < len(text); cut++ {
		var out bytes.Buffer
		r := NewRedactor(&out, secrets)
		r.Write([]byte(text[:cut]))
		r.Write([]byte(text[cut:]))
		r.Flush()
		if out.String() != "x [L] y" {
			t.Fatalf("cut at %d: %s", cut, out.String())
		}
	}
	// The short one alone still goes, once the longer one cannot be it.
	var out bytes.Buffer
	r := NewRedactor(&out, secrets)
	r.Write([]byte("x abcdefgh"))
	r.Write([]byte("XYZ y"))
	r.Flush()
	if out.String() != "x [S]XYZ y" {
		t.Fatalf("short value: %s", out.String())
	}
}

// Round 5: an escape whose decoded form is the escape character itself
// (%25, \\, \, %) is read both ways, so a value holding it as
// written is found as written and encoded.
func TestRound5RedactLiteralSelfEscapes(t *testing.T) {
	bs := `\`
	for _, c := range []struct{ value, text string }{
		{"tok%25enABCDEF", "x=tok%25enABCDEF;"},
		{"tok%25enABCDEF", "x=tok%2525enABCDEF;"},
		{"ab" + bs + bs + "cdefghij", "v=ab" + bs + bs + "cdefghij;"},
		{"ab" + bs + bs + "cdefghij", `{"v":"ab` + bs + bs + bs + bs + `cdefghij"}`},
		{"ab" + bs + "u005cdefgh", "v=ab" + bs + "u005cdefgh;"},
		{"ab" + bs + "u0025defgh", "v=ab" + bs + "u0025defgh;"},
		{"pass%41word-123", "pw=pass%41word-123;"},
		{"pass%41word-123", "pw=pass%2541word-123;"},
		{"plus+value-99", "q=plus+value-99"},
		{"plus+value-99", "q=plus%2Bvalue-99"},
	} {
		secrets := []Secret{{Value: c.value, Placeholder: "[X]"}}
		if got := RedactString(c.text, secrets); !strings.Contains(got, "[X]") || strings.Contains(got, c.value) {
			t.Errorf("%q in %q: %q", c.value, c.text, got)
		}
		// And streamed, cut anywhere.
		want := RedactString(c.text, secrets)
		for cut := 0; cut <= len(c.text); cut++ {
			var out bytes.Buffer
			r := NewRedactor(&out, secrets)
			_, _ = r.Write([]byte(c.text[:cut]))
			_, _ = r.Write([]byte(c.text[cut:]))
			_ = r.Flush()
			if out.String() != want {
				t.Errorf("%q cut at %d: %q, want %q", c.text, cut, out.String(), want)
				break
			}
		}
	}
}

// Round 5: values that overlap without one being a prefix of the other are
// replaced together, in one stream or cut anywhere.
func TestRound5RedactOverlappingValues(t *testing.T) {
	secrets := []Secret{{Value: "12345678", Placeholder: "[S]"}, {Value: "5678abcdefgh", Placeholder: "[L]"}}
	text := "x 12345678abcdefgh y 5678abcdefgh z 12345678 w"
	want := "x [S][L] y [L] z [S] w"
	if got := RedactString(text, secrets); got != want {
		t.Fatalf("got %q want %q", got, want)
	}
	for cut := 0; cut <= len(text); cut++ {
		var out bytes.Buffer
		r := NewRedactor(&out, secrets)
		_, _ = r.Write([]byte(text[:cut]))
		_, _ = r.Write([]byte(text[cut:]))
		_ = r.Flush()
		if out.String() != want {
			t.Fatalf("cut %d: %q", cut, out.String())
		}
	}
	var out bytes.Buffer
	r := NewRedactor(&out, secrets)
	for i := 0; i < len(text); i++ {
		_, _ = r.Write([]byte{text[i]})
	}
	_ = r.Flush()
	if out.String() != want {
		t.Fatalf("byte by byte: %q", out.String())
	}
	// One inside another adds nothing; the outer one is named.
	inner := []Secret{{Value: "abcdefgh", Placeholder: "[S]"}, {Value: "abcdefgh%41ZZ", Placeholder: "[L]"}}
	if got := RedactString("x abcdefgh%2541ZZ y", inner); got != "x [L] y" {
		t.Fatalf("nested: %q", got)
	}
}
