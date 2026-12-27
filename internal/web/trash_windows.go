package web

import (
	"errors"
	"fmt"
	"os"
	"runtime"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	createCOM          = windows.NewLazySystemDLL("ole32.dll").NewProc("CoCreateInstance")
	shellItem          = windows.NewLazySystemDLL("shell32.dll").NewProc("SHCreateItemFromParsingName")
	fileOperationClass = windows.GUID{Data1: 0x3ad05575, Data2: 0x8857, Data3: 0x4850, Data4: [8]byte{0x92, 0x77, 0x11, 0xb8, 0x5b, 0xdb, 0x8e, 0x09}}
	fileOperationIID   = windows.GUID{Data1: 0x947aab5f, Data2: 0x0a5c, Data3: 0x4c13, Data4: [8]byte{0xb4, 0xd6, 0x4b, 0xf7, 0x83, 0x6f, 0xc9, 0xf8}}
	shellItemIID       = windows.GUID{Data1: 0x43826d1e, Data2: 0xe718, Data3: 0x42ee, Data4: [8]byte{0xbc, 0x55, 0xa1, 0xe2, 0x61, 0xc3, 0x7b, 0xfe}}
	progressSinkIID    = windows.GUID{Data1: 0x04b0f1a7, Data2: 0x9490, Data3: 0x44bc, Data4: [8]byte{0x96, 0xe1, 0x42, 0x96, 0xa3, 0x12, 0x52, 0xe2}}
	unknownIID         = windows.GUID{Data4: [8]byte{0xc0, 0, 0, 0, 0, 0, 0, 0x46}}
)

// IFileOperation can silently switch to a permanent delete if the volume
// cannot recycle an item. Veto that operation in PreDeleteItem, before the
// shell touches the directory. This static COM sink lives for the process.
var recycleSink = &recycleVTable
var recycleVTable = func() [19]uintptr {
	cb := windows.NewCallback
	query := cb(func(self uintptr, id *windows.GUID, out *uintptr) uintptr {
		if *id != progressSinkIID && *id != unknownIID {
			*out = 0
			return 0x80004002 // E_NOINTERFACE
		}
		*out = self
		return 0
	})
	retain := cb(func(uintptr) uintptr { return 1 })
	preDelete := cb(func(_, flags, _ uintptr) uintptr {
		if flags&0x80 == 0 { // TSF_DELETE_RECYCLE_IF_POSSIBLE
			return 0x80004004 // E_ABORT
		}
		return 0
	})
	one := cb(func(uintptr) uintptr { return 0 })
	two := cb(func(uintptr, uintptr) uintptr { return 0 })
	three := cb(func(uintptr, uintptr, uintptr) uintptr { return 0 })
	four := cb(func(uintptr, uintptr, uintptr, uintptr) uintptr { return 0 })
	five := cb(func(uintptr, uintptr, uintptr, uintptr, uintptr) uintptr { return 0 })
	six := cb(func(uintptr, uintptr, uintptr, uintptr, uintptr, uintptr) uintptr { return 0 })
	seven := cb(func(uintptr, uintptr, uintptr, uintptr, uintptr, uintptr, uintptr) uintptr { return 0 })
	eight := cb(func(uintptr, uintptr, uintptr, uintptr, uintptr, uintptr, uintptr, uintptr) uintptr { return 0 })
	return [19]uintptr{query, retain, retain, one, two, four, six, five, seven, five, seven, preDelete, five, four, eight, three, one, one, one}
}()

func moveToTrash(path string) error {
	if len(path) < 3 || path[1] != ':' {
		return errors.New("only local drives support recycling")
	}
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return err
	}
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	if err := windows.CoInitializeEx(0, windows.COINIT_APARTMENTTHREADED); err != nil {
		return err
	}
	defer windows.CoUninitialize()
	var op, item **[23]uintptr
	hr, _, _ := createCOM.Call(uintptr(unsafe.Pointer(&fileOperationClass)), 0, 1, uintptr(unsafe.Pointer(&fileOperationIID)), uintptr(unsafe.Pointer(&op)))
	if int32(hr) < 0 {
		return fmt.Errorf("Recycle Bin unavailable (0x%x)", uint32(hr))
	}
	self := uintptr(unsafe.Pointer(op))
	defer syscall.SyscallN((*op)[2], self) // IUnknown::Release
	hr, _, _ = shellItem.Call(uintptr(unsafe.Pointer(name)), 0, uintptr(unsafe.Pointer(&shellItemIID)), uintptr(unsafe.Pointer(&item)))
	if int32(hr) < 0 {
		return fmt.Errorf("cannot locate folder (0x%x)", uint32(hr))
	}
	defer syscall.SyscallN((*item)[2], uintptr(unsafe.Pointer(item)))
	// SetOperationFlags: FOFX_RECYCLEONDELETE | FOFX_EARLYFAILURE | FOF_NO_UI
	hr, _, _ = syscall.SyscallN((*op)[5], self, 0x80000|0x100000|0x614)
	if int32(hr) >= 0 {
		hr, _, _ = syscall.SyscallN((*op)[18], self, uintptr(unsafe.Pointer(item)), uintptr(unsafe.Pointer(&recycleSink))) // DeleteItem
	}
	if int32(hr) >= 0 {
		hr, _, _ = syscall.SyscallN((*op)[21], self) // PerformOperations
	}
	if int32(hr) < 0 {
		return fmt.Errorf("Recycle Bin operation failed (0x%x)", uint32(hr))
	}
	if _, err := os.Lstat(path); !os.IsNotExist(err) {
		return errors.New("folder is in use or the Recycle Bin is unavailable")
	}
	return nil
}
