//go:build windows && (amd64 || arm64)

package egress

import "unsafe"

// The sizes fwpmtypes.h gives these structures on 64-bit Windows; a
// mismatch fails the build rather than corrupting a call.
var (
	_ [unsafe.Sizeof(fwpmFilter0{}) - 200]struct{}
	_ [200 - unsafe.Sizeof(fwpmFilter0{})]struct{}
	_ [unsafe.Sizeof(fwpmFilterCondition0{}) - 40]struct{}
	_ [40 - unsafe.Sizeof(fwpmFilterCondition0{})]struct{}
	_ [unsafe.Sizeof(fwpmSession0{}) - 72]struct{}
	_ [72 - unsafe.Sizeof(fwpmSession0{})]struct{}
	_ [unsafe.Sizeof(fwpmSublayer0{}) - 72]struct{}
	_ [72 - unsafe.Sizeof(fwpmSublayer0{})]struct{}
	_ [unsafe.Sizeof(fwpmAction0{}) - 20]struct{}
	_ [20 - unsafe.Sizeof(fwpmAction0{})]struct{}
	_ [unsafe.Offsetof(fwpmFilter0{}.action) - 128]struct{}
	_ [128 - unsafe.Offsetof(fwpmFilter0{}.action)]struct{}
	_ [unsafe.Offsetof(fwpmFilter0{}.filterID) - 176]struct{}
	_ [176 - unsafe.Offsetof(fwpmFilter0{}.filterID)]struct{}
)

var (
	_ [unsafe.Sizeof(shellExecuteInfo{}) - 112]struct{}
	_ [112 - unsafe.Sizeof(shellExecuteInfo{})]struct{}
)
