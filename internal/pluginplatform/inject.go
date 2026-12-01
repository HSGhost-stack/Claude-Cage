package pluginplatform

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"unicode"
)

// Ways a secret is filled into a request. They are fixed when the secret is
// added, so a plugin cannot move a secret into a part of the request that
// the provider would echo back.
const (
	InjectHeader = "header"
	InjectQuery  = "query"
	InjectJSON   = "json"
)

// MaxJSONBody is the largest request body a json injection buffers.
const MaxJSONBody = 16 << 20

// Inject says where the secret goes.
type Inject struct {
	Type string `json:"type"`
	// Name is the header or query parameter.
	Name string `json:"name,omitempty"`
	// Prefix goes before the value in a header, as "Bearer ".
	Prefix string `json:"prefix,omitempty"`
	// Field is the top-level field of a JSON object body.
	Field string `json:"field,omitempty"`
}

var (
	headerName = regexp.MustCompile(`^[A-Za-z0-9!#$%&'*+.^_|~-]{1,64}$`)
	paramName  = regexp.MustCompile(`^[A-Za-z0-9._~-]{1,64}$`)
)

// forbiddenHeaders are never set by a plugin nor by a secret: they belong to
// the connection or to the way the request is carried.
//
// Accept-Encoding and the range headers are never passed on either: the
// answer is redacted, which needs it whole and in plain bytes. The transport
// asks for compression itself and decompresses before redaction.
var forbiddenHeaders = []string{"host", "content-length", "transfer-encoding", "connection", "upgrade", "te", "trailer", "keep-alive", "expect",
	"accept-encoding", "range", "if-range"}

// ForbiddenHeader reports whether a request header may not be passed on.
func ForbiddenHeader(name string) bool {
	lower := strings.ToLower(name)
	return slices.Contains(forbiddenHeaders, lower) || strings.HasPrefix(lower, "proxy-") || strings.HasPrefix(lower, "x-plugin-")
}

// Check reports whether the rule is one Cage accepts.
func (in Inject) Check() error {
	switch in.Type {
	case InjectHeader:
		if !headerName.MatchString(in.Name) || ForbiddenHeader(in.Name) || in.Field != "" {
			return Fail(CodeBadRequest, "注入的请求头名称无效")
		}
		if len(in.Prefix) > 32 || strings.ContainsFunc(in.Prefix, func(r rune) bool { return r > unicode.MaxASCII || unicode.IsControl(r) }) {
			return Fail(CodeBadRequest, "请求头前缀最多 32 个可见字符")
		}
	case InjectQuery:
		if !paramName.MatchString(in.Name) || in.Prefix != "" || in.Field != "" {
			return Fail(CodeBadRequest, "注入的查询参数名称无效")
		}
	case InjectJSON:
		if in.Field == "" || len(in.Field) > 64 || strings.ContainsFunc(in.Field, unicode.IsControl) || in.Name != "" || in.Prefix != "" {
			return Fail(CodeBadRequest, "注入的 JSON 字段名称无效")
		}
	default:
		return Fail(CodeBadRequest, "注入方式只能是 header、query 或 json")
	}
	return nil
}

// Describe is the rule as the user reads it.
func (in Inject) Describe() string {
	switch in.Type {
	case InjectHeader:
		if in.Prefix != "" {
			return "请求头 " + in.Name + ": " + in.Prefix + "<密钥>"
		}
		return "请求头 " + in.Name
	case InjectQuery:
		return "查询参数 " + in.Name
	case InjectJSON:
		return "JSON 字段 " + in.Field
	}
	return ""
}

// Apply fills value into the request: the header is set, replacing any the
// plugin sent of that name; the query parameter replaces any of that name,
// keeping the others in their order; the JSON field is set in the object
// body, which is read whole, up to MaxJSONBody.
func (in Inject) Apply(req *http.Request, value string) error {
	switch in.Type {
	case InjectHeader:
		req.Header.Set(in.Name, in.Prefix+value)
	case InjectQuery:
		var kept []string
		if req.URL.RawQuery != "" {
			for _, part := range strings.Split(req.URL.RawQuery, "&") {
				key, _, _ := strings.Cut(part, "=")
				if unescaped, err := url.QueryUnescape(key); err == nil && unescaped == in.Name {
					continue
				}
				kept = append(kept, part)
			}
		}
		kept = append(kept, url.QueryEscape(in.Name)+"="+url.QueryEscape(value))
		req.URL.RawQuery = strings.Join(kept, "&")
	case InjectJSON:
		var body []byte
		if req.Body != nil {
			var err error
			body, err = io.ReadAll(io.LimitReader(req.Body, MaxJSONBody+1))
			_ = req.Body.Close()
			if err != nil {
				return Fail(CodeBadRequest, "读取请求内容失败")
			}
		}
		if len(body) > MaxJSONBody {
			return Fail(CodeTooLarge, "JSON 请求内容超过 16 MiB")
		}
		object := map[string]json.RawMessage{}
		decoder := json.NewDecoder(bytes.NewReader(body))
		decoder.UseNumber()
		if len(bytes.TrimSpace(body)) > 0 {
			if err := decoder.Decode(&object); err != nil || decoder.More() || object == nil {
				return Fail(CodeBadRequest, "请求内容必须是一个 JSON 对象")
			}
		}
		encoded, _ := json.Marshal(value)
		object[in.Field] = encoded
		out, err := json.Marshal(object)
		if err != nil {
			return Fail(CodeBadRequest, "请求内容必须是一个 JSON 对象")
		}
		req.Body = io.NopCloser(bytes.NewReader(out))
		req.ContentLength = int64(len(out))
		req.Header.Set("Content-Type", "application/json")
	default:
		return Fail(CodeBadRequest, "注入方式无效")
	}
	return nil
}
