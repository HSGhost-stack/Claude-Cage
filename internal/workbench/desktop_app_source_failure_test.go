package workbench

import (
	"errors"
	"strings"
	"testing"
)

func TestDesktopAppSourceFailureExplainsVendorRetries(t *testing.T) {
	log := strings.Join([]string{
		"正在准备安装依赖…",
		"urllib.error.URLError: <urlopen error [SSL: UNEXPECTED_EOF_WHILE_READING] EOF occurred in violation of protocol (_ssl.c:1029)>",
		"获取最新版本信息失败，5 秒后重试（2/3）…",
		"urllib.error.URLError: <urlopen error [SSL: UNEXPECTED_EOF_WHILE_READING] EOF occurred in violation of protocol (_ssl.c:1029)>",
		"获取最新版本信息失败，10 秒后重试（3/3）…",
		"urllib.error.URLError: <urlopen error [SSL: UNEXPECTED_EOF_WHILE_READING] EOF occurred in violation of protocol (_ssl.c:1029)>",
		"APP_SOURCE_FAILED step=获取最新版本信息 attempts=3",
		"",
	}, "\n")
	err := desktopAppSourceFailure("安装或更新环境软件", errors.New("exit status 1"), log)
	if err == nil {
		t.Fatal("the vendor failure was not recognized")
	}
	text := err.Error()
	for _, want := range []string{"重试 3 次后仍未能获取最新版本信息", "UNEXPECTED_EOF_WHILE_READING", "429", "更新 / 修复安装"} {
		if !strings.Contains(text, want) {
			t.Errorf("message lacks %q: %s", want, text)
		}
	}
	if strings.Contains(text, "秒后重试") {
		t.Errorf("retry notices were repeated as the reason: %s", text)
	}
	if desktopAppSourceFailure("安装或更新环境软件", errors.New("exit status 1"), "APT_FAILED exit=100 command=apt-get install x\n") != nil {
		t.Fatal("an APT failure was taken for a vendor site failure")
	}
}
