// Package pluginplatform holds the parts of the plugin platform API that do
// not depend on the workbench: error codes, host patterns, how a secret is
// filled into a request, the request envelope of inject-send, and the
// streaming redaction of secret values. The API itself is served by the
// workbench; see docs/plugins.md, 「密钥与节点出口」.
package pluginplatform

import (
	"encoding/json"
	"errors"
	"net/http"
)

// Error codes. They are part of the plugin contract: plugins branch on them,
// so a code is never renamed or reused for something else.
const (
	CodeUnauthorized        = "unauthorized"
	CodeNotSupported        = "not_supported"
	CodeBadRequest          = "bad_request"
	CodeNotFound            = "not_found"
	CodeConflict            = "conflict"
	CodeHostNotAllowed      = "host_not_allowed"
	CodeURLNotAllowed       = "url_not_allowed"
	CodeNodeNotFound        = "node_not_found"
	CodeNodeNotApproved     = "node_not_approved"
	CodeNodeOffline         = "node_offline"
	CodeEgressClosed        = "egress_closed"
	CodeVaultLocked         = "vault_locked"
	CodeUserCancelled       = "user_cancelled"
	CodeUserDenied          = "user_denied"
	CodeApprovalTimeout     = "approval_timeout"
	CodeBusy                = "busy"
	CodeTooLarge            = "too_large"
	CodeUpstreamUnreachable = "upstream_unreachable"
	CodeUpstreamTimeout     = "upstream_timeout"
	CodeNetnsFailed         = "netns_failed"
	CodeReloginRequired     = "relogin_required"
	CodeInternal            = "internal"
)

var codeStatus = map[string]int{
	CodeUnauthorized:        http.StatusUnauthorized,
	CodeNotSupported:        http.StatusNotFound,
	CodeBadRequest:          http.StatusBadRequest,
	CodeNotFound:            http.StatusNotFound,
	CodeConflict:            http.StatusConflict,
	CodeHostNotAllowed:      http.StatusForbidden,
	CodeURLNotAllowed:       http.StatusForbidden,
	CodeNodeNotFound:        http.StatusNotFound,
	CodeNodeNotApproved:     http.StatusForbidden,
	CodeNodeOffline:         http.StatusServiceUnavailable,
	CodeEgressClosed:        http.StatusServiceUnavailable,
	CodeVaultLocked:         http.StatusLocked,
	CodeUserCancelled:       http.StatusConflict,
	CodeUserDenied:          http.StatusForbidden,
	CodeApprovalTimeout:     http.StatusRequestTimeout,
	CodeBusy:                http.StatusTooManyRequests,
	CodeTooLarge:            http.StatusRequestEntityTooLarge,
	CodeUpstreamUnreachable: http.StatusBadGateway,
	CodeUpstreamTimeout:     http.StatusGatewayTimeout,
	CodeNetnsFailed:         http.StatusInternalServerError,
	CodeReloginRequired:     http.StatusForbidden,
	CodeInternal:            http.StatusInternalServerError,
}

// Error is a failure the API reports to a plugin. Message is shown to the
// user and never holds a secret value or an address of a node.
type Error struct {
	Code    string
	Message string
}

func (e *Error) Error() string { return e.Message }

// Status is the HTTP status the code is answered with.
func (e *Error) Status() int {
	if status, ok := codeStatus[e.Code]; ok {
		return status
	}
	return http.StatusInternalServerError
}

// Fail makes an Error.
func Fail(code, message string) *Error { return &Error{Code: code, Message: message} }

// AsError turns any error into an Error: one that is not becomes internal,
// without its text, which may hold details meant for the diagnostics only.
func AsError(err error) *Error {
	if failure, ok := errors.AsType[*Error](err); ok {
		return failure
	}
	return Fail(CodeInternal, "内部错误，请查看 Cage 诊断信息")
}

// ErrorHeader carries the code of a failure of inject-send, so a plugin can
// tell it from the provider's own answer, which carries UpstreamHeader.
const (
	ErrorHeader    = "X-Plugin-Error"
	UpstreamHeader = "X-Plugin-Upstream"
	RequestHeader  = "X-Plugin-Request"
)

// WriteError answers with the error as the contract describes it.
func WriteError(w http.ResponseWriter, err error) {
	failure := AsError(err)
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set(ErrorHeader, failure.Code)
	w.WriteHeader(failure.Status())
	_ = json.NewEncoder(w).Encode(map[string]any{"error": map[string]string{"code": failure.Code, "message": failure.Message}})
}
