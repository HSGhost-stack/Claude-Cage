//go:build windows

package egress

import (
	"errors"
	"fmt"
	"runtime"
	"unsafe"

	"golang.org/x/sys/windows"
)

// The Windows Filtering Platform types, laid out as fwpmtypes.h and
// fwptypes.h declare them (the same layout wireguard-windows uses).

type fwpByteBlob struct {
	size uint32
	data *byte
}

type fwpmDisplayData0 struct {
	name        *uint16
	description *uint16
}

type fwpValue0 struct {
	kind  uint32
	value uintptr
}

type fwpmFilterCondition0 struct {
	fieldKey  windows.GUID
	matchType uint32
	value     fwpValue0
}

type fwpmAction0 struct {
	kind       uint32
	filterType windows.GUID
}

type fwpmFilter0 struct {
	filterKey           windows.GUID
	displayData         fwpmDisplayData0
	flags               uint32
	providerKey         *windows.GUID
	providerData        fwpByteBlob
	layerKey            windows.GUID
	subLayerKey         windows.GUID
	weight              fwpValue0
	numFilterConditions uint32
	filterCondition     *fwpmFilterCondition0
	action              fwpmAction0
	providerContextKey  [2]uint64
	reserved            *windows.GUID
	filterID            uint64
	effectiveWeight     fwpValue0
}

type fwpmSession0 struct {
	sessionKey           windows.GUID
	displayData          fwpmDisplayData0
	flags                uint32
	txnWaitTimeoutInMSec uint32
	processID            uint32
	sid                  *windows.SID
	username             *uint16
	kernelMode           int32
}

type fwpmSublayer0 struct {
	subLayerKey  windows.GUID
	displayData  fwpmDisplayData0
	flags        uint32
	providerKey  *windows.GUID
	providerData fwpByteBlob
	weight       uint16
}

type fwpV4AddrAndMask struct {
	addr uint32
	mask uint32
}

type fwpV6AddrAndMask struct {
	addr         [16]byte
	prefixLength uint8
}

const (
	fwpUint8             = 1
	fwpUint16            = 2
	fwpByteBlobType      = 12
	fwpSecurityDescType  = 14
	fwpV4AddrMask        = 0x100
	fwpV6AddrMask        = 0x101
	fwpMatchEqual        = 0
	fwpMatchNotEqual     = 10
	fwpActionBlock       = 0x1001
	fwpActionPermit      = 0x1002
	filterFlagPersistent = 0x1
	filterFlagClearRight = 0x8
	sublayerPersistent   = 0x1
	sessionFlagDynamic   = 0x1
	rpcAuthnDefault      = 0xFFFFFFFF
)

var (
	layerConnectV4 = windows.GUID{Data1: 0xc38d57d1, Data2: 0x05a7, Data3: 0x4c33, Data4: [8]byte{0x90, 0x4f, 0x7f, 0xbc, 0xee, 0xe6, 0x0e, 0x82}}
	layerConnectV6 = windows.GUID{Data1: 0x4a72393b, Data2: 0x319f, Data3: 0x44bc, Data4: [8]byte{0x84, 0xc3, 0xba, 0x54, 0xdc, 0xb3, 0xb6, 0xb4}}
	layerAcceptV4  = windows.GUID{Data1: 0xe1cd9fe7, Data2: 0xf4b5, Data3: 0x4273, Data4: [8]byte{0x96, 0xc0, 0x59, 0x2e, 0x48, 0x7b, 0x86, 0x50}}
	layerAcceptV6  = windows.GUID{Data1: 0xa3b42c97, Data2: 0x9f04, Data3: 0x4672, Data4: [8]byte{0xb8, 0x7e, 0xce, 0xe9, 0xc4, 0x83, 0x25, 0x7f}}

	conditionUserID     = windows.GUID{Data1: 0xaf043a0a, Data2: 0xb34d, Data3: 0x4f86, Data4: [8]byte{0x97, 0x9c, 0xc9, 0x03, 0x71, 0xaf, 0x6e, 0x66}}
	conditionAppID      = windows.GUID{Data1: 0xd78e1e87, Data2: 0x8644, Data3: 0x4ea5, Data4: [8]byte{0x94, 0x37, 0xd8, 0x09, 0xec, 0xef, 0xc9, 0x71}}
	conditionRemoteAddr = windows.GUID{Data1: 0xb235ae9a, Data2: 0x1d64, Data3: 0x49b8, Data4: [8]byte{0xa4, 0x4c, 0x5f, 0xf3, 0xd9, 0x09, 0x50, 0x45}}
	conditionRemotePort = windows.GUID{Data1: 0xc35a604d, Data2: 0xd22b, Data3: 0x4e1a, Data4: [8]byte{0x91, 0xb4, 0x68, 0xf6, 0x74, 0xee, 0x67, 0x4b}}
)

var (
	fwpuclnt                  = windows.NewLazySystemDLL("fwpuclnt.dll")
	procFwpmEngineOpen0       = fwpuclnt.NewProc("FwpmEngineOpen0")
	procFwpmEngineClose0      = fwpuclnt.NewProc("FwpmEngineClose0")
	procFwpmSubLayerAdd0      = fwpuclnt.NewProc("FwpmSubLayerAdd0")
	procFwpmFilterAdd0        = fwpuclnt.NewProc("FwpmFilterAdd0")
	procFwpmTransactionBegin0 = fwpuclnt.NewProc("FwpmTransactionBegin0")
	procFwpmTransactionCommit = fwpuclnt.NewProc("FwpmTransactionCommit0")
	procFwpmTransactionAbort0 = fwpuclnt.NewProc("FwpmTransactionAbort0")
	procFwpmGetAppIDFromFile0 = fwpuclnt.NewProc("FwpmGetAppIdFromFileName0")
	procFwpmFreeMemory0       = fwpuclnt.NewProc("FwpmFreeMemory0")
)

func fwpCall(proc *windows.LazyProc, args ...uintptr) error {
	if err := proc.Find(); err != nil {
		return err
	}
	r, _, _ := proc.Call(args...)
	if r != 0 {
		return windows.Errno(r)
	}
	return nil
}

// Session is an open connection to the filtering engine.
type Session struct {
	handle uintptr
}

// OpenSession connects to the filtering engine. Filters added in a dynamic
// session disappear when it closes or the process ends.
func OpenSession(dynamic bool) (*Session, error) {
	var session fwpmSession0
	if dynamic {
		session.flags = sessionFlagDynamic
	}
	session.txnWaitTimeoutInMSec = 5000
	var handle uintptr
	if err := fwpCall(procFwpmEngineOpen0, 0, rpcAuthnDefault, 0, uintptr(unsafe.Pointer(&session)), uintptr(unsafe.Pointer(&handle))); err != nil {
		return nil, fmt.Errorf("open the filtering engine: %w", err)
	}
	return &Session{handle: handle}, nil
}

func (s *Session) Close() {
	if s.handle != 0 {
		_ = fwpCall(procFwpmEngineClose0, s.handle)
		s.handle = 0
	}
}

// Match says how the filters tell marked programs apart.
type Match int

const (
	// MatchDenyMarker puts the marked condition (MarkedSDDL, not granted)
	// on every filter.
	MatchDenyMarker Match = iota
	// MatchPermitUnmarked adds a top permit for tokens that pass
	// MarkedSDDL and leaves the other filters without a user condition.
	// The probe tries it as the alternative.
	MatchPermitUnmarked
)

// InstallOptions say how filters are added.
type InstallOptions struct {
	Sublayer   windows.GUID
	Persistent bool
	Match      Match
	// Apps, if set, limits every filter to these programs (the probe keeps
	// its filters to its own children this way).
	Apps []string
	// Keys, if set, gives each filter a fixed key, in order, so they can be
	// found again; otherwise the engine picks.
	Keys []windows.GUID
	// ObjectSD, if set, is the security descriptor given to the sublayer
	// and filters, so a user without administrator rights can read them.
	ObjectSD *windows.SECURITY_DESCRIPTOR
	// Description is stored on the sublayer (the installation's signature).
	Description string
	// Replace removes the fixed-key installation first, in the same
	// transaction, so there is no moment without filters.
	Replace bool
}

// Install adds a sublayer and filters, all or nothing.
func (s *Session) Install(filters []Filter, opts InstallOptions) error {
	marked, err := windows.SecurityDescriptorFromString(MarkedSDDL)
	if err != nil {
		return fmt.Errorf("marker security descriptor: %w", err)
	}
	var appIDs []*fwpByteBlob
	defer func() {
		for _, id := range appIDs {
			procFwpmFreeMemory0.Call(uintptr(unsafe.Pointer(&id)))
		}
	}()
	for _, app := range opts.Apps {
		name, err := windows.UTF16PtrFromString(app)
		if err != nil {
			return err
		}
		var id *fwpByteBlob
		if err := fwpCall(procFwpmGetAppIDFromFile0, uintptr(unsafe.Pointer(name)), uintptr(unsafe.Pointer(&id))); err != nil {
			return fmt.Errorf("app id for %s: %w", app, err)
		}
		appIDs = append(appIDs, id)
	}
	if err := fwpCall(procFwpmTransactionBegin0, s.handle, 0); err != nil {
		return fmt.Errorf("begin transaction: %w", err)
	}
	committed := false
	defer func() {
		if !committed {
			_ = fwpCall(procFwpmTransactionAbort0, s.handle)
		}
	}()
	if opts.Replace {
		if err := s.removeAll(); err != nil {
			return err
		}
	}
	objectSD := uintptr(unsafe.Pointer(opts.ObjectSD))
	sublayerName, _ := windows.UTF16PtrFromString("Cage command egress")
	var description *uint16
	if opts.Description != "" {
		description, _ = windows.UTF16PtrFromString(opts.Description)
	}
	sublayer := fwpmSublayer0{subLayerKey: opts.Sublayer, displayData: fwpmDisplayData0{name: sublayerName, description: description}, weight: 0xFFFF}
	if opts.Persistent {
		sublayer.flags = sublayerPersistent
	}
	if err := fwpCall(procFwpmSubLayerAdd0, s.handle, uintptr(unsafe.Pointer(&sublayer)), objectSD); err != nil {
		return fmt.Errorf("add sublayer: %w", err)
	}
	all := filters
	if opts.Match == MatchPermitUnmarked {
		var extra []Filter
		for _, layer := range []Layer{ConnectV4, ConnectV6, AcceptV4, AcceptV6} {
			extra = append(extra, Filter{Name: "unmarked programs", Layer: layer, Permit: true, Weight: 15})
		}
		all = append(extra, filters...)
	}
	sdBlob := fwpByteBlob{size: uint32(marked.Length()), data: (*byte)(unsafe.Pointer(marked))}
	for i, f := range all {
		var conditions []fwpmFilterCondition0
		var keep []any
		userMatch, withUser := uint32(fwpMatchNotEqual), opts.Match == MatchDenyMarker
		if opts.Match == MatchPermitUnmarked && f.Weight == 15 {
			userMatch, withUser = fwpMatchEqual, true
		}
		if withUser {
			conditions = append(conditions, fwpmFilterCondition0{fieldKey: conditionUserID, matchType: userMatch,
				value: fwpValue0{kind: fwpSecurityDescType, value: uintptr(unsafe.Pointer(&sdBlob))}})
		}
		for _, id := range appIDs {
			conditions = append(conditions, fwpmFilterCondition0{fieldKey: conditionAppID, matchType: fwpMatchEqual,
				value: fwpValue0{kind: fwpByteBlobType, value: uintptr(unsafe.Pointer(id))}})
		}
		if f.Remote.IsValid() {
			if f.Remote.Addr().Is4() {
				a := f.Remote.Addr().As4()
				mask := uint32(0xFFFFFFFF) << (32 - f.Remote.Bits())
				if f.Remote.Bits() == 0 {
					mask = 0
				}
				v4 := &fwpV4AddrAndMask{addr: uint32(a[0])<<24 | uint32(a[1])<<16 | uint32(a[2])<<8 | uint32(a[3]), mask: mask}
				keep = append(keep, v4)
				conditions = append(conditions, fwpmFilterCondition0{fieldKey: conditionRemoteAddr, matchType: fwpMatchEqual,
					value: fwpValue0{kind: fwpV4AddrMask, value: uintptr(unsafe.Pointer(v4))}})
			} else {
				v6 := &fwpV6AddrAndMask{addr: f.Remote.Addr().As16(), prefixLength: uint8(f.Remote.Bits())}
				keep = append(keep, v6)
				conditions = append(conditions, fwpmFilterCondition0{fieldKey: conditionRemoteAddr, matchType: fwpMatchEqual,
					value: fwpValue0{kind: fwpV6AddrMask, value: uintptr(unsafe.Pointer(v6))}})
			}
		}
		if f.Port != 0 {
			conditions = append(conditions, fwpmFilterCondition0{fieldKey: conditionRemotePort, matchType: fwpMatchEqual,
				value: fwpValue0{kind: fwpUint16, value: uintptr(f.Port)}})
		}
		name, _ := windows.UTF16PtrFromString("Cage: " + f.Name)
		filter := fwpmFilter0{
			displayData: fwpmDisplayData0{name: name},
			layerKey:    layerGUID(f.Layer),
			subLayerKey: opts.Sublayer,
			weight:      fwpValue0{kind: fwpUint8, value: uintptr(f.Weight)},
			action:      fwpmAction0{kind: fwpActionBlock},
		}
		if i < len(opts.Keys) {
			filter.filterKey = opts.Keys[i]
		}
		if f.Permit {
			filter.action.kind = fwpActionPermit
		} else {
			// Nothing in a lower sublayer can permit what this blocks.
			filter.flags |= filterFlagClearRight
		}
		if opts.Persistent {
			filter.flags |= filterFlagPersistent
		}
		if len(conditions) > 0 {
			filter.numFilterConditions = uint32(len(conditions))
			filter.filterCondition = &conditions[0]
		}
		var id uint64
		err := fwpCall(procFwpmFilterAdd0, s.handle, uintptr(unsafe.Pointer(&filter)), objectSD, uintptr(unsafe.Pointer(&id)))
		runtime.KeepAlive(conditions)
		runtime.KeepAlive(keep)
		runtime.KeepAlive(name)
		if err != nil {
			return fmt.Errorf("add filter %q (%s): %w", f.Name, f.Layer, err)
		}
	}
	runtime.KeepAlive(marked)
	runtime.KeepAlive(sdBlob)
	if err := fwpCall(procFwpmTransactionCommit, s.handle); err != nil {
		return fmt.Errorf("commit: %w", err)
	}
	committed = true
	return nil
}

func layerGUID(l Layer) windows.GUID {
	switch l {
	case ConnectV6:
		return layerConnectV6
	case AcceptV4:
		return layerAcceptV4
	case AcceptV6:
		return layerAcceptV6
	}
	return layerConnectV4
}

// ErrNotElevated says the engine refused because the process is not
// running as administrator.
var ErrNotElevated = errors.New("administrator rights are needed to add filters")
