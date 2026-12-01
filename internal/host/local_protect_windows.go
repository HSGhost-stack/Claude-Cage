//go:build windows

package host

import (
	"errors"
	"unsafe"

	"golang.org/x/sys/windows"
)

// localProtectEntropy ties what ProtectLocal seals to this use, so another
// program of the same user that calls DPAPI without it cannot open it.
var localProtectEntropy = []byte("Cage local protection v1")

// LocalProtection names what ProtectLocal adds on this system.
const LocalProtection = "dpapi"

// ProtectLocal seals data to the current Windows user on this computer
// with DPAPI, on top of whatever sealing data already has.
func ProtectLocal(data []byte) ([]byte, error) {
	return dpapi(data, true)
}

// UnprotectLocal opens what ProtectLocal sealed.
func UnprotectLocal(data []byte) ([]byte, error) {
	return dpapi(data, false)
}

func dpapi(data []byte, protect bool) ([]byte, error) {
	if len(data) == 0 {
		return nil, errors.New("nothing to protect")
	}
	in := windows.DataBlob{Size: uint32(len(data)), Data: &data[0]}
	entropy := windows.DataBlob{Size: uint32(len(localProtectEntropy)), Data: &localProtectEntropy[0]}
	var out windows.DataBlob
	var err error
	if protect {
		err = windows.CryptProtectData(&in, nil, &entropy, 0, nil, windows.CRYPTPROTECT_UI_FORBIDDEN, &out)
	} else {
		err = windows.CryptUnprotectData(&in, nil, &entropy, 0, nil, windows.CRYPTPROTECT_UI_FORBIDDEN, &out)
	}
	if err != nil {
		return nil, err
	}
	defer windows.LocalFree(windows.Handle(unsafe.Pointer(out.Data)))
	result := make([]byte, out.Size)
	copy(result, unsafe.Slice(out.Data, out.Size))
	if !protect {
		clear(unsafe.Slice(out.Data, out.Size))
	}
	return result, nil
}
