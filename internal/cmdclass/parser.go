package cmdclass

import (
	"bufio"
	"context"
	_ "embed"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"strings"
	"sync"
	"time"
	"unicode/utf16"
)

//go:embed parse.ps1
var parseScript string

// parseTimeout bounds one parse; a parser that takes longer is restarted.
const parseTimeout = 15 * time.Second

// Parser keeps one PowerShell process that only parses commands, so each
// command costs a parse rather than a PowerShell start. It never runs what
// it parses.
type Parser struct {
	// Program is the PowerShell to parse with: the one the command will run
	// in, since 5.1 and 7 differ in what they accept.
	Program string
	// Env, if set, is the parser's environment.
	Env []string
	// Prepare, if set, adjusts the process before it starts.
	Prepare func(*exec.Cmd)

	mu   sync.Mutex
	proc *exec.Cmd
	in   io.WriteCloser
	out  *bufio.Reader
}

// ParseError is a command PowerShell itself cannot parse.
type ParseError struct{ Messages []string }

func (e *ParseError) Error() string {
	return "PowerShell 无法解析这条命令：" + strings.Join(e.Messages, "；")
}

type parseReply struct {
	OK     bool            `json:"ok"`
	Errors []string        `json:"errors"`
	AST    json.RawMessage `json:"ast"`
}

// Parse returns command's syntax tree as JSON.
func (p *Parser) Parse(ctx context.Context, command string) (json.RawMessage, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.proc == nil {
		if err := p.start(); err != nil {
			return nil, fmt.Errorf("无法启动命令解析器：%w", err)
		}
	}
	request := base64.StdEncoding.EncodeToString([]byte(command)) + "\n"
	type answer struct {
		line string
		err  error
	}
	done := make(chan answer, 1)
	in, out := p.in, p.out
	go func() {
		if _, err := io.WriteString(in, request); err != nil {
			done <- answer{err: err}
			return
		}
		line, err := out.ReadString('\n')
		done <- answer{line, err}
	}()
	timer := time.NewTimer(parseTimeout)
	defer timer.Stop()
	var got answer
	select {
	case got = <-done:
	case <-ctx.Done():
		p.stop()
		return nil, ctx.Err()
	case <-timer.C:
		p.stop()
		return nil, errors.New("命令解析器没有及时回应")
	}
	if got.err != nil {
		p.stop()
		return nil, fmt.Errorf("命令解析器出错：%w", got.err)
	}
	var reply parseReply
	if err := json.Unmarshal([]byte(got.line), &reply); err != nil {
		p.stop()
		return nil, fmt.Errorf("命令解析器的回应无法读取：%w", err)
	}
	if !reply.OK {
		return nil, &ParseError{Messages: reply.Errors}
	}
	return reply.AST, nil
}

func (p *Parser) start() error {
	// The script goes as -EncodedCommand (base64 of UTF-16LE), so no quote
	// in it depends on how a command line is split.
	cmd := exec.Command(p.Program, "-NoLogo", "-NoProfile", "-NonInteractive", "-EncodedCommand", encodedScript())
	if p.Env != nil {
		cmd.Env = p.Env
	}
	if p.Prepare != nil {
		p.Prepare(cmd)
	}
	in, err := cmd.StdinPipe()
	if err != nil {
		return err
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	if err := cmd.Start(); err != nil {
		return err
	}
	p.proc, p.in, p.out = cmd, in, bufio.NewReaderSize(out, 1<<16)
	return nil
}

func encodedScript() string {
	units := utf16.Encode([]rune(parseScript))
	raw := make([]byte, 0, len(units)*2)
	for _, u := range units {
		raw = append(raw, byte(u), byte(u>>8))
	}
	return base64.StdEncoding.EncodeToString(raw)
}

func (p *Parser) stop() {
	if p.proc == nil {
		return
	}
	_ = p.in.Close()
	if p.proc.Process != nil {
		_ = p.proc.Process.Kill()
	}
	_ = p.proc.Wait()
	p.proc, p.in, p.out = nil, nil, nil
}

// Close ends the parser process.
func (p *Parser) Close() {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.stop()
}
