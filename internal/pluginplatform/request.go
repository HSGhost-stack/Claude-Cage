package pluginplatform

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"regexp"
	"strings"
	"time"
)

// Limits of inject-send.
const (
	DefaultTimeout = 300 * time.Second
	MaxTimeout     = 3600 * time.Second
	maxEnvelope    = 64 << 10
)

// SendRequest is what a plugin sends in RequestHeader: the request to make,
// without the secret.
type SendRequest struct {
	Credential string            `json:"credential"`
	Method     string            `json:"method"`
	URL        string            `json:"url"`
	Headers    map[string]string `json:"headers,omitempty"`
	// Timeout is in seconds; 0 means DefaultTimeout.
	Timeout int `json:"timeout,omitempty"`
}

var methodName = regexp.MustCompile(`^[A-Z]{3,7}$`)

// allowedMethods are the methods inject-send makes. CONNECT and TRACE never.
var allowedMethods = map[string]bool{"GET": true, "HEAD": true, "POST": true, "PUT": true, "PATCH": true, "DELETE": true, "OPTIONS": true}

// ParseSendRequest reads RequestHeader: base64url of JSON, padded or not.
func ParseSendRequest(header string) (SendRequest, error) {
	var request SendRequest
	if header == "" || len(header) > maxEnvelope*2 {
		return request, Fail(CodeBadRequest, "缺少 "+RequestHeader+" 请求头")
	}
	raw, err := base64.RawURLEncoding.DecodeString(strings.TrimRight(header, "="))
	if err != nil {
		return request, Fail(CodeBadRequest, RequestHeader+" 不是 base64url 编码")
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&request); err != nil || decoder.More() {
		return request, Fail(CodeBadRequest, RequestHeader+" 的内容无效")
	}
	if !ValidID(request.Credential) {
		return request, Fail(CodeBadRequest, "credential 无效")
	}
	if !methodName.MatchString(request.Method) || !allowedMethods[request.Method] {
		return request, Fail(CodeBadRequest, "不支持的请求方法")
	}
	if request.Timeout < 0 || time.Duration(request.Timeout)*time.Second > MaxTimeout {
		return request, Fail(CodeBadRequest, "timeout 超出范围")
	}
	if len(request.Headers) > 64 {
		return request, Fail(CodeTooLarge, "请求头过多")
	}
	for name, value := range request.Headers {
		if !headerName.MatchString(name) || strings.ContainsAny(value, "\x00\r\n") || len(value) > 16<<10 {
			return request, Fail(CodeBadRequest, "请求头 "+name+" 无效")
		}
	}
	return request, nil
}

// Duration is the request's timeout.
func (r SendRequest) Duration() time.Duration {
	if r.Timeout == 0 {
		return DefaultTimeout
	}
	return time.Duration(r.Timeout) * time.Second
}

// OutgoingHeaders are the plugin's headers that may be passed on, without
// the ones the secret's rule sets.
func (r SendRequest) OutgoingHeaders(inject Inject) http.Header {
	header := http.Header{}
	for name, value := range r.Headers {
		if ForbiddenHeader(name) || inject.Type == InjectHeader && strings.EqualFold(name, inject.Name) {
			continue
		}
		header.Set(name, value)
	}
	return header
}

// hopHeaders are not passed back from the provider.
var hopHeaders = []string{"Connection", "Keep-Alive", "Proxy-Authenticate", "Proxy-Authorization", "Te", "Trailer", "Transfer-Encoding", "Upgrade", "Set-Cookie", "Set-Cookie2", "Content-Length"}

// ResponseHeaders are the provider's headers passed back to the plugin.
func ResponseHeaders(in http.Header) http.Header {
	out := in.Clone()
	for _, name := range hopHeaders {
		out.Del(name)
	}
	for name := range out {
		if strings.HasPrefix(strings.ToLower(name), "x-plugin-") {
			out.Del(name)
		}
	}
	return out
}

var credentialID = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,63}$`)

// ValidID reports whether id names a credential within its plugin.
func ValidID(id string) bool { return credentialID.MatchString(id) && !strings.Contains(id, "..") }

// Handle is the full name of a credential.
func Handle(plugin, id string) string { return plugin + "/" + id }

// SplitHandle reads a handle back.
func SplitHandle(handle string) (plugin, id string, ok bool) {
	plugin, id, ok = strings.Cut(handle, "/")
	return plugin, id, ok && plugin != "" && ValidID(id)
}

// Placeholder replaces a secret's value wherever it shows up.
func Placeholder(handle string) string { return "[secret:" + handle + "]" }
