package hostbridge

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"golang.org/x/text/encoding/simplifiedchinese"
)

// gbkCodec stands in for the Windows ANSI code page 936 in these tests.
type gbkCodec struct{}

func (gbkCodec) Decode(b []byte) string {
	out, err := simplifiedchinese.GBK.NewDecoder().Bytes(b)
	if err != nil {
		return string(bytes.ToValidUTF8(b, []byte("\uFFFD")))
	}
	return string(out)
}

func (gbkCodec) LeadByte(b byte) bool { return b >= 0x81 && b <= 0xFE }

func gbk(t *testing.T, s string) []byte {
	t.Helper()
	out, err := simplifiedchinese.GBK.NewEncoder().Bytes([]byte(s))
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func decodeWrites(codec ansiCodec, writes ...[]byte) string {
	var sink bytes.Buffer
	dec := newOutputDecoder(&sink, codec)
	for _, w := range writes {
		_, _ = dec.Write(w)
	}
	dec.Flush()
	return sink.String()
}

func TestOutputDecoderLeavesUTF8Untouched(t *testing.T) {
	for _, text := range []string{
		"plain ascii\r\nsecond line\n",
		"构建完成，0 个错误\n😀 ü ñ\n",
		"no newline at the end: 中文",
	} {
		if got := decodeWrites(gbkCodec{}, []byte(text)); got != text {
			t.Fatalf("decoded %q as %q", text, got)
		}
	}
}

func TestOutputDecoderDecodesSvnStyleGBK(t *testing.T) {
	// svn writes in the ANSI code page when it ignores the console's.
	var raw []byte
	raw = append(raw, gbk(t, "A    资源\\中文.txt\r\n")...)
	raw = append(raw, gbk(t, "M    脚本\\界面.cs\r\n")...)
	raw = append(raw, gbk(t, "提交后的版本为 123。\r\n")...)
	want := "A    资源\\中文.txt\r\nM    脚本\\界面.cs\r\n提交后的版本为 123。\r\n"
	if got := decodeWrites(gbkCodec{}, raw); got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
}

func TestOutputDecoderDecodesMixedOutputLineByLine(t *testing.T) {
	// PowerShell's own lines are UTF-8, the program it ran wrote GBK.
	var raw []byte
	raw = append(raw, "开始更新：😀\n"...)
	raw = append(raw, gbk(t, "正在升级 '项目'：\n")...)
	raw = append(raw, "U    Assets/a.cs\n"...)
	raw = append(raw, gbk(t, "更新到版本 42。\n")...)
	raw = append(raw, "完成 ✓"...)
	want := "开始更新：😀\n正在升级 '项目'：\nU    Assets/a.cs\n更新到版本 42。\n完成 ✓"
	if got := decodeWrites(gbkCodec{}, raw); got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
}

func TestOutputDecoderJoinsCharactersSplitAcrossWrites(t *testing.T) {
	// 中 is D6 D0 in GBK.
	zh := gbk(t, "中文\n")
	if got := decodeWrites(gbkCodec{}, zh[:1], zh[1:3], zh[3:]); got != "中文\n" {
		t.Fatalf("GBK split: got %q", got)
	}
	// 中 is E4 B8 AD in UTF-8.
	utf := []byte("中文\n")
	if got := decodeWrites(gbkCodec{}, utf[:1], utf[1:2], utf[2:4], utf[4:]); got != "中文\n" {
		t.Fatalf("UTF-8 split: got %q", got)
	}
	emoji := []byte("ok 😀")
	if got := decodeWrites(gbkCodec{}, emoji[:4], emoji[4:6], emoji[6:]); got != "ok 😀" {
		t.Fatalf("emoji split: got %q", got)
	}
}

func TestOutputDecoderShowsPartialLinesAtOnce(t *testing.T) {
	// A progress line rewritten with \r never ends, and a background job is
	// read while it runs: only an incomplete character may be held back.
	var sink bytes.Buffer
	dec := newOutputDecoder(&sink, gbkCodec{})
	_, _ = dec.Write([]byte("进度 10%\r"))
	if sink.String() != "进度 10%\r" {
		t.Fatalf("UTF-8 partial line held back: %q", sink.String())
	}
	sink.Reset()
	_, _ = dec.Write(gbk(t, "导入 50%\r"))
	if sink.String() != "导入 50%\r" {
		t.Fatalf("GBK partial line held back: %q", sink.String())
	}
	sink.Reset()
	half := gbk(t, "导入")
	_, _ = dec.Write(half[:3])
	if sink.String() != "导" {
		t.Fatalf("complete GBK character held back or lead byte leaked: %q", sink.String())
	}
	_, _ = dec.Write(half[3:])
	if sink.String() != "导入" {
		t.Fatalf("got %q", sink.String())
	}
}

func TestOutputDecoderFlushesWhatIsLeft(t *testing.T) {
	if got := decodeWrites(gbkCodec{}, []byte("abc\xd6")); got != "abc\uFFFD" {
		t.Fatalf("dangling GBK lead byte: got %q", got)
	}
	// Whatever a cut-off ending decodes to, it reaches Claude as UTF-8.
	if got := decodeWrites(gbkCodec{}, []byte("abc\xe4\xb8")); !strings.HasPrefix(got, "abc") || !utf8.ValidString(got) {
		t.Fatalf("dangling UTF-8 start: got %q", got)
	}
}

func TestOutputDecoderDropsOnlyTheLeadingBOM(t *testing.T) {
	if got := decodeWrites(gbkCodec{}, []byte("\xef\xbb\xbfhello\n")); got != "hello\n" {
		t.Fatalf("got %q", got)
	}
	if got := decodeWrites(gbkCodec{}, []byte("\xef"), []byte("\xbb"), []byte("\xbfhi")); got != "hi" {
		t.Fatalf("split BOM: got %q", got)
	}
	if got := decodeWrites(gbkCodec{}, []byte("a\n\xef\xbb\xbfb")); got != "a\n\uFEFFb" {
		t.Fatalf("a BOM later in the output is data: got %q", got)
	}
}

func TestOutputDecoderWithoutCodecPassesBytesThrough(t *testing.T) {
	raw := append([]byte("\xef\xbb\xbfx "), gbk(t, "中文")...)
	if got := decodeWrites(nil, raw); got != string(raw) {
		t.Fatalf("got %q", got)
	}
}

func TestCommandOutputIsDecodedBeforeItIsCollected(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses a POSIX shell")
	}
	saved := outputCodec
	outputCodec = func() ansiCodec { return gbkCodec{} }
	t.Cleanup(func() { outputCodec = saved })
	dir := t.TempDir()
	// 中文 in GBK, then UTF-8 on the next line.
	command := `printf '\326\320\316\304\n'; printf '\344\270\255\n'; printf '\326'`
	out, err := (Command{Dirs: func() []string { return []string{dir} }}).run(context.Background(), commandInput{Command: command})
	if err != nil {
		t.Fatal(err)
	}
	if out.Output != "中文\n中\n\uFFFD" {
		t.Fatalf("foreground output %q", out.Output)
	}

	jobs := NewJobs()
	t.Cleanup(jobs.Close)
	c := Command{Dirs: func() []string { return []string{dir} }, Jobs: jobs}
	started, err := c.run(context.Background(), commandInput{Command: command, Background: true})
	if err != nil {
		t.Fatal(err)
	}
	done, _, err := jobs.read(context.Background(), jobInput{Job: started.Job, Wait: 20})
	if err != nil || done.Running {
		t.Fatalf("job %+v, %v", done, err)
	}
	if done.Output != "中文\n中\n\uFFFD" || done.NextOffset != len(done.Output) {
		t.Fatalf("job output %q, next %d", done.Output, done.NextOffset)
	}
	tail, _, _ := jobs.read(context.Background(), jobInput{Job: started.Job, Offset: len("中文\n")})
	if tail.Output != "中\n\uFFFD" {
		t.Fatalf("offset read %q", tail.Output)
	}
}

func TestPickDefaultShell(t *testing.T) {
	if got := pickDefaultShell(func() bool { return true }); got != "pwsh" {
		t.Fatalf("with pwsh: %q", got)
	}
	if got := pickDefaultShell(func() bool { return false }); got != "powershell" {
		t.Fatalf("without pwsh: %q", got)
	}
}

// approvalSeen runs one command through a bridge whose approval records the
// request and refuses it, so nothing runs.
func approvalSeen(t *testing.T, in commandInput) CommandRequest {
	t.Helper()
	var seen CommandRequest
	token, _ := NewToken()
	dir := t.TempDir()
	bridge, err := Start(token, Command{
		Dirs: func() []string { return []string{dir} },
		Approve: func(_ context.Context, req CommandRequest) error {
			seen = req
			return errors.New("refused by the test")
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = bridge.Close() })
	if _, result := call(t, bridge, in); !result.IsError {
		t.Fatal("the refused command ran")
	}
	return seen
}

func TestDefaultShellIsResolvedBeforeApproval(t *testing.T) {
	saved := defaultShell
	defaultShell = func() string { return "pwsh" }
	t.Cleanup(func() { defaultShell = saved })
	// Approval, classification and the run must all see the same shell.
	for _, name := range []string{"", "default", " Default "} {
		if seen := approvalSeen(t, commandInput{Command: "Get-Date", Shell: name}); seen.Shell != "pwsh" {
			t.Fatalf("shell %q reached approval as %q", name, seen.Shell)
		}
	}
	if seen := approvalSeen(t, commandInput{Command: "date", Shell: "bash"}); seen.Shell != "bash" {
		t.Fatalf("an explicit shell was replaced: %q", seen.Shell)
	}
}

func TestEncodingPrefixIsNotPartOfTheApprovedCommand(t *testing.T) {
	saved := defaultShell
	defaultShell = func() string { return "powershell" }
	t.Cleanup(func() { defaultShell = saved })
	command := "Write-Output '" + strings.Repeat("x", 4000-len("Write-Output ''")) + "'"
	if len(command) != 4000 {
		t.Fatalf("fixture is %d long", len(command))
	}
	seen := approvalSeen(t, commandInput{Command: command})
	// The 4000 cap and the classification judge exactly what Claude wrote.
	if seen.Command != command || strings.Contains(seen.Command, "OutputEncoding") {
		t.Fatalf("approval saw %d chars: %.80q", len(seen.Command), seen.Command)
	}
	args := powerShellArgs(command)
	if got := args[len(args)-1]; got != psEncodingPrefix+command || len(got) <= 4000 {
		t.Fatalf("run argument %.80q", got)
	}
}

func TestPowerShellArgs(t *testing.T) {
	args := powerShellArgs("svn status")
	want := []string{"-NoLogo", "-NoProfile", "-NonInteractive", "-Command", psEncodingPrefix + "svn status"}
	if strings.Join(args, "\x00") != strings.Join(want, "\x00") {
		t.Fatalf("got %q", args)
	}
	// Same line, so line numbers in errors stay those Claude wrote; no
	// quotes or backslashes, which powershell.exe's command line mangles.
	if strings.ContainsAny(psEncodingPrefix, "\"\\\r\n") || !strings.HasSuffix(psEncodingPrefix, ";") {
		t.Fatalf("prefix %q", psEncodingPrefix)
	}
}

func TestRunCommandDescriptionStatesTheDefaultShell(t *testing.T) {
	for _, note := range []string{windowsShellNote, unixShellNote} {
		if word, found := CheckTextWording(note); found {
			t.Fatalf("reserved word %q in %q", word, note)
		}
	}
	if !strings.Contains(windowsShellNote, "pwsh") || !strings.Contains(windowsShellNote, "5.1") || !strings.Contains(windowsShellNote, "UTF-8") {
		t.Fatalf("windows note %q", windowsShellNote)
	}
	tool := Command{}.tool()
	if word, found := CheckWording(tool); found {
		t.Fatalf("reserved word %q in run_command", word)
	}
	if !strings.HasSuffix(tool.Description, shellNote) {
		t.Fatalf("description %q", tool.Description)
	}
}

// TestEncodingPrefixWithRealPowerShell runs the prefix in a real PowerShell
// when CAGE_PWSH names one (pwsh 7 runs on Linux too); Windows PowerShell
// 5.1 is checked on the user's computer.
func TestEncodingPrefixWithRealPowerShell(t *testing.T) {
	program := os.Getenv("CAGE_PWSH")
	if program == "" {
		t.Skip("set CAGE_PWSH to a pwsh executable")
	}
	run := func(command string) (string, int) {
		t.Helper()
		ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, program, powerShellArgs(command)...)
		out, err := cmd.CombinedOutput()
		var exit *exec.ExitError
		if err != nil && !errors.As(err, &exit) {
			t.Fatal(err)
		}
		return string(out), cmd.ProcessState.ExitCode()
	}
	if out, code := run("Write-Output '中文😀 ü'"); out != "中文😀 ü\n" || code != 0 {
		t.Fatalf("output %q, exit %d", out, code)
	}
	if out, code := run("$null"); out != "" || code != 0 {
		t.Fatalf("the prefix printed %q, exit %d", out, code)
	}
	if _, code := run("exit 3"); code != 3 {
		t.Fatalf("exit %d", code)
	}
	if out, _ := run("$Error.Count; [System.Console]::OutputEncoding.WebName; $OutputEncoding.WebName; $OutputEncoding.GetPreamble().Length"); out != "0\nutf-8\nutf-8\n0\n" {
		t.Fatalf("state after the prefix %q", out)
	}
	// pwsh 7 shows "2 | <line>", Windows PowerShell 5.1 "line:2".
	if out, _ := run("Write-Output ok\nGet-Item /no/such/path -ErrorAction Stop"); !strings.Contains(out, "ok") || !strings.Contains(out, "2 | ") || strings.Contains(out, "1 | ") || strings.Contains(out, "OutputEncoding") {
		t.Fatalf("an error on line 2 is reported as %q", out)
	}
	if out, _ := run("$e=$null; $null=[System.Management.Automation.Language.Parser]::ParseInput('" + strings.ReplaceAll(psEncodingPrefix, "'", "''") + "', [ref]$null, [ref]$e); $e.Count"); out != "0\n" {
		t.Fatalf("the prefix does not parse: %q", out)
	}
}
