package hostbridge

import (
	"bytes"
	"io"
	"sync"
	"unicode/utf8"
)

// psEncodingPrefix sets UTF-8 for PowerShell's console output and input and
// for text it pipes to programs, ahead of every PowerShell command:
//   - [Console]::OutputEncoding is what PowerShell writes its own output in
//     (it would otherwise use the OEM code page and turn whatever that lacks
//     into '?'), and it sets the console's output code page, which programs
//     that follow the console write in too;
//   - [Console]::InputEncoding sets the console's input code page;
//   - $OutputEncoding is what PowerShell pipes strings to programs in
//     (ASCII by default in Windows PowerShell 5.1).
//
// It is added only when the process is started, after the command was
// approved and classified, so it counts toward neither. It stays on the
// first line, so errors name the lines Claude wrote; it has no quotes or
// backslashes, which powershell.exe's command line mangles; it calls no
// command, so nothing in the command can stand in for one; the encoding has
// no BOM, which Windows PowerShell would otherwise send ahead of piped text.
// Where a console setting fails it is skipped silently and its error is
// taken out of $Error.
const psEncodingPrefix = "try{[System.Console]::OutputEncoding=[System.Text.UTF8Encoding]::new($false)}catch{$Error.RemoveAt(0)};" +
	"try{[System.Console]::InputEncoding=[System.Text.UTF8Encoding]::new($false)}catch{$Error.RemoveAt(0)};" +
	"$OutputEncoding=[System.Text.UTF8Encoding]::new($false);"

// powerShellArgs are the arguments that run command in powershell.exe or
// pwsh.exe, with the encoding set first.
func powerShellArgs(command string) []string {
	return []string{"-NoLogo", "-NoProfile", "-NonInteractive", "-Command", psEncodingPrefix + command}
}

// pickDefaultShell is the shell a Windows command runs in when Claude names
// none: PowerShell 7 when it is installed, otherwise Windows PowerShell 5.1.
// Cage never installs PowerShell 7.
func pickDefaultShell(havePwsh func() bool) string {
	if havePwsh() {
		return "pwsh"
	}
	return "powershell"
}

// Notes on the default shell, at the end of run_command's description.
const (
	windowsShellNote = " On Windows the default shell is PowerShell 7 (pwsh) when it is installed, otherwise Windows PowerShell 5.1." +
		" PowerShell commands start with UTF-8 console input and output already set, and output is always returned as UTF-8."
	unixShellNote = ""
)

// ansiCodec is the system's ANSI code page (936, GBK, on Chinese Windows),
// which programs that ignore the console's code page write in.
type ansiCodec interface {
	// Decode turns text in the code page into UTF-8.
	Decode([]byte) string
	// LeadByte reports whether b starts a two-byte character.
	LeadByte(b byte) bool
}

// outputCodec is the code page command output falls back to; nil leaves the
// output as it is.
var outputCodec = systemCodec

var utf8BOM = []byte{0xEF, 0xBB, 0xBF}

// outputDecoder turns command output into UTF-8 on its way to out. Each line
// that is valid UTF-8 passes unchanged and any other is decoded from the
// ANSI code page, so the lines of a program that writes in the code page
// and PowerShell's own UTF-8 lines are each read right. The part of a write
// after its last newline is decoded at once the same way, holding back only
// a character cut in two, so progress lines and a running job's output show
// up as they come. A BOM at the very start is dropped. Without a codec the
// bytes pass through unchanged. Flush writes what is held back once the
// command has ended.
type outputDecoder struct {
	mu      sync.Mutex
	out     io.Writer
	codec   ansiCodec
	pending []byte
	started bool
}

func newOutputDecoder(out io.Writer, codec ansiCodec) *outputDecoder {
	return &outputDecoder{out: out, codec: codec}
}

func (d *outputDecoder) Write(p []byte) (int, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.codec == nil {
		return d.out.Write(p)
	}
	written := len(p)
	buf := append(d.pending, p...)
	d.pending = nil
	if !d.started {
		if len(buf) < len(utf8BOM) && bytes.HasPrefix(utf8BOM, buf) {
			d.pending = buf
			return written, nil
		}
		d.started = true
		buf = bytes.TrimPrefix(buf, utf8BOM)
	}
	var out []byte
	for {
		i := bytes.IndexByte(buf, '\n')
		if i < 0 {
			break
		}
		out = append(out, d.line(buf[:i+1])...)
		buf = buf[i+1:]
	}
	if len(buf) > 0 {
		text, keep := d.partial(buf)
		out = append(out, text...)
		d.pending = append([]byte(nil), keep...)
	}
	if len(out) > 0 {
		if _, err := d.out.Write(out); err != nil {
			return written, err
		}
	}
	return written, nil
}

// Flush writes what Write held back.
func (d *outputDecoder) Flush() {
	d.mu.Lock()
	defer d.mu.Unlock()
	if len(d.pending) == 0 {
		return
	}
	_, _ = d.out.Write(d.line(d.pending))
	d.pending = nil
}

func (d *outputDecoder) line(b []byte) []byte {
	if utf8.Valid(b) {
		return b
	}
	return []byte(d.codec.Decode(b))
}

// partial decodes text that does not end a line, returning the bytes of a
// last character that is not complete yet.
func (d *outputDecoder) partial(b []byte) (text, keep []byte) {
	if cut := incompleteRune(b); utf8.Valid(b[:len(b)-cut]) {
		return b[:len(b)-cut], b[len(b)-cut:]
	}
	end := len(b)
	for i := 0; i < len(b); {
		if !d.codec.LeadByte(b[i]) {
			i++
			continue
		}
		if i+1 == len(b) {
			end = i
			break
		}
		i += 2
	}
	return []byte(d.codec.Decode(b[:end])), b[end:]
}

// incompleteRune is how many bytes at the end of b start a UTF-8 character
// that the bytes still to come would complete.
func incompleteRune(b []byte) int {
	for n := 1; n <= utf8.UTFMax-1 && n <= len(b); n++ {
		c := b[len(b)-n]
		if utf8.RuneStart(c) {
			if c >= 0xC0 && !utf8.FullRune(b[len(b)-n:]) {
				return n
			}
			return 0
		}
	}
	return 0
}
