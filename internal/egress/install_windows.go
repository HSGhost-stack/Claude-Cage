//go:build windows

package egress

import (
	"errors"
	"fmt"
	"strings"
	"unsafe"

	"golang.org/x/sys/windows"
)

// The persistent installation uses a fixed sublayer and fixed filter keys
// (the base key with the filter's index in its last byte), so it can be
// found, checked and removed without enumerating the engine.
var (
	persistentSublayer = windows.GUID{Data1: 0x6c616763, Data2: 0x6567, Data3: 0x4572, Data4: [8]byte{0x65, 0x73, 0x73, 0x2d, 0x73, 0x75, 0x62, 0x31}}
	filterKeyBase      = windows.GUID{Data1: 0x6c616763, Data2: 0x6567, Data3: 0x4572, Data4: [8]byte{0x65, 0x73, 0x73, 0x2d, 0x66, 0x6c, 0x74, 0x00}}
)

// maxFilters bounds the filters one installation may have.
const maxFilters = 256

// objectSDDL lets administrators and the system manage the sublayer and
// filters and every signed-in user read them, so Cage can check them
// without administrator rights.
const objectSDDL = "O:BAG:BAD:(A;;GA;;;SY)(A;;GA;;;BA)(A;;GR;;;AU)"

func filterKey(index int) windows.GUID {
	key := filterKeyBase
	key.Data4[7] = byte(index)
	return key
}

var (
	procFwpmFilterDeleteByKey0   = fwpuclnt.NewProc("FwpmFilterDeleteByKey0")
	procFwpmSubLayerDeleteByKey0 = fwpuclnt.NewProc("FwpmSubLayerDeleteByKey0")
	procFwpmFilterGetByKey0      = fwpuclnt.NewProc("FwpmFilterGetByKey0")
	procFwpmSubLayerGetByKey0    = fwpuclnt.NewProc("FwpmSubLayerGetByKey0")
)

const (
	fwpErrFilterNotFound   = 0x80320003
	fwpErrSublayerNotFound = 0x80320007
	fwpErrInUse            = 0x80320006
)

// installPersistent replaces whatever is installed with the filters for w.
// It needs administrator rights.
func installPersistent(w Whitelist) error {
	filters, err := Plan(w)
	if err != nil {
		return err
	}
	if len(filters) > maxFilters {
		return fmt.Errorf("too many whitelist entries (%d filters, at most %d)", len(filters), maxFilters)
	}
	session, err := OpenSession(false)
	if err != nil {
		return err
	}
	defer session.Close()
	sd, err := windows.SecurityDescriptorFromString(objectSDDL)
	if err != nil {
		return err
	}
	keys := make([]windows.GUID, len(filters))
	for i := range filters {
		keys[i] = filterKey(i)
	}
	return session.Install(filters, InstallOptions{Sublayer: persistentSublayer, Persistent: true, Match: MatchDenyMarker,
		Keys: keys, ObjectSD: sd, Description: Signature(w), Replace: true})
}

// removePersistent takes the installation away. It needs administrator
// rights.
func removePersistent() error {
	session, err := OpenSession(false)
	if err != nil {
		return err
	}
	defer session.Close()
	if err := fwpCall(procFwpmTransactionBegin0, session.handle, 0); err != nil {
		return err
	}
	if err := session.removeAll(); err != nil {
		_ = fwpCall(procFwpmTransactionAbort0, session.handle)
		return err
	}
	return fwpCall(procFwpmTransactionCommit, session.handle)
}

func (s *Session) removeAll() error {
	for i := 0; i < maxFilters; i++ {
		key := filterKey(i)
		if err := fwpCall(procFwpmFilterDeleteByKey0, s.handle, uintptr(unsafe.Pointer(&key))); err != nil && !isErrno(err, fwpErrFilterNotFound) {
			return fmt.Errorf("remove filter %d: %w", i, err)
		}
	}
	key := persistentSublayer
	if err := fwpCall(procFwpmSubLayerDeleteByKey0, s.handle, uintptr(unsafe.Pointer(&key))); err != nil && !isErrno(err, fwpErrSublayerNotFound) {
		return fmt.Errorf("remove sublayer: %w", err)
	}
	return nil
}

func isErrno(err error, code uintptr) bool {
	var errno windows.Errno
	return errors.As(err, &errno) && uintptr(errno) == code
}

// verifyPersistent reads the installation back and compares it with the
// plan for w, without administrator rights.
func verifyPersistent(w Whitelist) (State, string, bool) {
	filters, err := Plan(w)
	if err != nil {
		return StateMismatch, "白名单无效", false
	}
	session, err := OpenSession(false)
	if err != nil {
		return StateBroken, "无法连接筛选引擎", isErrno(errors.Unwrap(err), uintptr(windows.ERROR_ACCESS_DENIED))
	}
	defer session.Close()
	var sublayer *fwpmSublayer0
	key := persistentSublayer
	if err := fwpCall(procFwpmSubLayerGetByKey0, session.handle, uintptr(unsafe.Pointer(&key)), uintptr(unsafe.Pointer(&sublayer))); err != nil {
		switch {
		case isErrno(err, fwpErrSublayerNotFound):
			return StateMissing, "", false
		case isErrno(err, uintptr(windows.ERROR_ACCESS_DENIED)):
			return StateBroken, "", true
		}
		return StateBroken, "无法读取规则", false
	}
	description := windows.UTF16PtrToString(sublayer.displayData.description)
	procFwpmFreeMemory0.Call(uintptr(unsafe.Pointer(&sublayer)))
	if description != Signature(w) {
		if !strings.HasPrefix(description, fmt.Sprintf("cage-egress v%d ", PlanVersion)) {
			return StateMismatch, "规则版本已过期", false
		}
		return StateMismatch, "规则与当前白名单不一致", false
	}
	for i, f := range filters {
		var got *fwpmFilter0
		key := filterKey(i)
		if err := fwpCall(procFwpmFilterGetByKey0, session.handle, uintptr(unsafe.Pointer(&key)), uintptr(unsafe.Pointer(&got))); err != nil {
			if isErrno(err, fwpErrFilterNotFound) {
				return StateMismatch, fmt.Sprintf("缺少第 %d 条规则", i+1), false
			}
			if isErrno(err, uintptr(windows.ERROR_ACCESS_DENIED)) {
				return StateBroken, "", true
			}
			return StateBroken, "无法读取规则", false
		}
		ok := got.layerKey == layerGUID(f.Layer) && got.subLayerKey == persistentSublayer &&
			got.action.kind == map[bool]uint32{true: fwpActionPermit, false: fwpActionBlock}[f.Permit] &&
			uint8(got.weight.value) == f.Weight && windows.UTF16PtrToString(got.displayData.name) == "Cage: "+f.Name &&
			int(got.numFilterConditions) == conditionCount(f)
		procFwpmFreeMemory0.Call(uintptr(unsafe.Pointer(&got)))
		if !ok {
			return StateMismatch, fmt.Sprintf("第 %d 条规则内容不符", i+1), false
		}
	}
	// Nothing beyond the plan: a permit left over would widen it.
	var extra *fwpmFilter0
	next := filterKey(len(filters))
	if err := fwpCall(procFwpmFilterGetByKey0, session.handle, uintptr(unsafe.Pointer(&next)), uintptr(unsafe.Pointer(&extra))); err == nil {
		procFwpmFreeMemory0.Call(uintptr(unsafe.Pointer(&extra)))
		return StateMismatch, "有多余的规则", false
	}
	return StateOK, "", false
}

func conditionCount(f Filter) int {
	n := 1 // the marked user condition
	if f.Remote.IsValid() {
		n++
	}
	if f.Port != 0 {
		n++
	}
	return n
}
