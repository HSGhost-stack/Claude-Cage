package workbench

import (
	"strings"

	"github.com/Lee-xeo/Claude-Cage/internal/diagnostics"
	"github.com/Lee-xeo/Claude-Cage/internal/usererror"
)

// appSourceFailureMarker is what linux-app-install.sh prints when a request to
// the vendor's site still failed after its retries.
const appSourceFailureMarker = "APP_SOURCE_FAILED step="

// desktopAppSourceFailure explains a plugin app installation that could not
// reach the vendor's site (the release lookup or the signing key) after the
// installer's own retries. It returns nil when the log has no such report.
func desktopAppSourceFailure(action string, cause error, log string) error {
	lines := strings.Split(strings.ReplaceAll(log, "\r", ""), "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		rest, ok := strings.CutPrefix(strings.TrimSpace(lines[i]), appSourceFailureMarker)
		if !ok {
			continue
		}
		step, attempts, _ := strings.Cut(rest, " attempts=")
		step = strings.TrimSpace(step)
		if step == "" {
			step = "访问官方站点"
		}
		var tail []string
		for j := i - 1; j >= 0 && len(tail) < aptTailLines; j-- {
			line := strings.TrimSpace(lines[j])
			// The retry notices say nothing the reason does not.
			if line == "" || strings.Contains(line, "秒后重试") {
				continue
			}
			tail = append([]string{clip(line, aptTailLineBytes)}, tail...)
		}
		reason := "多次重试后仍未能" + step
		if attempts = strings.TrimSpace(attempts); attempts != "" {
			reason = "重试 " + attempts + " 次后仍未能" + step
		}
		detail := "应用官方站点的请求没有成功"
		if len(tail) > 0 {
			detail += "；错误输出末尾：" + strings.Join(tail, " | ")
		}
		next := "这通常是代理出口暂时限制连接（例如住宅代理返回 429）、断开 TLS 握手或节点不稳定。请稍后在插件页点击“更新 / 修复安装”重试；反复失败时在“网络与代理”中换一个节点。"
		diagnostics.Log("error", "package-install", "reason="+reason+" "+detail)
		return usererror.New(action, reason, diagnostics.Redact(detail)+"。"+next, cause)
	}
	return nil
}
