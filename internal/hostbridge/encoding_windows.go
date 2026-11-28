//go:build windows

package hostbridge

import (
	"strings"
	"sync"
	"unicode/utf16"
	"unsafe"

	"golang.org/x/sys/windows"
)

// acpCodec decodes the system's ANSI code page with Windows itself, so it
// reads whatever code page this computer uses.
type acpCodec struct {
	cp   uint32
	lead [256]bool
}

var procGetCPInfo = windows.NewLazySystemDLL("kernel32.dll").NewProc("GetCPInfo")

// cpInfo is CPINFO.
type cpInfo struct {
	MaxCharSize uint32
	DefaultChar [2]byte
	LeadByte    [12]byte
}

var systemCodec = sync.OnceValue(func() ansiCodec {
	cp := windows.GetACP()
	if cp == 65001 {
		// The "use Unicode UTF-8" setting: there is nothing else to try.
		return nil
	}
	codec := &acpCodec{cp: cp}
	var info cpInfo
	if r, _, _ := procGetCPInfo.Call(uintptr(cp), uintptr(unsafe.Pointer(&info))); r != 0 {
		// Lead byte ranges come in pairs, ended by a zero pair.
		for i := 0; i+1 < len(info.LeadByte) && info.LeadByte[i] != 0; i += 2 {
			for b := int(info.LeadByte[i]); b <= int(info.LeadByte[i+1]); b++ {
				codec.lead[b] = true
			}
		}
	}
	return codec
})

func (c *acpCodec) LeadByte(b byte) bool { return c.lead[b] }

func (c *acpCodec) Decode(b []byte) string {
	if len(b) == 0 {
		return ""
	}
	n, err := windows.MultiByteToWideChar(c.cp, 0, &b[0], int32(len(b)), nil, 0)
	if err != nil || n <= 0 {
		return strings.ToValidUTF8(string(b), "\uFFFD")
	}
	wide := make([]uint16, n)
	if n, err = windows.MultiByteToWideChar(c.cp, 0, &b[0], int32(len(b)), &wide[0], n); err != nil || n <= 0 {
		return strings.ToValidUTF8(string(b), "\uFFFD")
	}
	return string(utf16.Decode(wide[:n]))
}
