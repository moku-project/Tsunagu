//go:build windows

package hostinfo

import (
	"errors"
	"runtime"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	procCoCreateInstance = windows.NewLazySystemDLL("ole32.dll").NewProc("CoCreateInstance")

	clsidNetworkListManager = windows.GUID{Data1: 0xDCB00C01, Data2: 0x570F, Data3: 0x4A9B, Data4: [8]byte{0x8D, 0x69, 0x19, 0x9F, 0xDB, 0xA5, 0x72, 0x3B}}
	iidNetworkCostManager   = windows.GUID{Data1: 0xDCB00008, Data2: 0x570F, Data3: 0x4A9B, Data4: [8]byte{0x8D, 0x69, 0x19, 0x9F, 0xDB, 0xA5, 0x72, 0x3B}}
)

// NLM_CONNECTION_COST flags.
const (
	costFixed                = 0x2
	costVariable             = 0x4
	costOverDataLimit        = 0x10000
	costRoaming              = 0x40000
	costApproachingDataLimit = 0x80000
	costLimited              = costFixed | costVariable | costOverDataLimit | costRoaming | costApproachingDataLimit
)

const (
	clsctxAll       = 0x17
	sFalse          = syscall.Errno(1)
	rpcEChangedMode = syscall.Errno(0x80010106)
)

type costManager struct{ vtbl *costManagerVtbl }

type costManagerVtbl struct {
	QueryInterface, AddRef, Release                     uintptr
	GetCost, GetDataPlanStatus, SetDestinationAddresses uintptr
}

// isMetered asks the Network List Manager, which Windows also uses for its own metered-connection setting.
func isMetered() (bool, bool) {
	// COM is set up per thread.
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	switch err := windows.CoInitializeEx(0, windows.COINIT_MULTITHREADED); {
	case err == nil, errors.Is(err, sFalse):
		defer windows.CoUninitialize()
	case errors.Is(err, rpcEChangedMode):
	default:
		return false, false
	}
	var m *costManager
	hr, _, _ := procCoCreateInstance.Call(
		uintptr(unsafe.Pointer(&clsidNetworkListManager)), 0, clsctxAll,
		uintptr(unsafe.Pointer(&iidNetworkCostManager)), uintptr(unsafe.Pointer(&m)))
	if hr != 0 || m == nil {
		return false, false
	}
	defer syscall.SyscallN(m.vtbl.Release, uintptr(unsafe.Pointer(m)))
	var cost uint32
	if hr, _, _ := syscall.SyscallN(m.vtbl.GetCost, uintptr(unsafe.Pointer(m)), uintptr(unsafe.Pointer(&cost)), 0); hr != 0 || cost == 0 {
		return false, false
	}
	return cost&costLimited != 0, true
}
