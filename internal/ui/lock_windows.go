//go:build windows

package ui

import (
	"errors"
	"syscall"
	"unsafe"
)

var (
	kernel32        = syscall.NewLazyDLL("kernel32.dll")
	procCreateMutex = kernel32.NewProc("CreateMutexW")
	procCloseHandle = kernel32.NewProc("CloseHandle")
)

const errAlreadyExists = 183

// AcquireWorkerLock ensures only one worker instance runs per machine.
func AcquireWorkerLock() (func(), error) {
	name, err := syscall.UTF16PtrFromString(`Local\AlgoDailyStatusWorkerLock`)
	if err != nil {
		return nil, err
	}
	handle, _, callErr := procCreateMutex.Call(0, 0, uintptr(unsafe.Pointer(name)))
	if handle == 0 {
		return nil, callErr
	}
	if errno, ok := callErr.(syscall.Errno); ok && errno == errAlreadyExists {
		_, _, _ = procCloseHandle.Call(handle)
		return nil, errors.New("another worker instance is already running")
	}
	return func() {
		_, _, _ = procCloseHandle.Call(handle)
	}, nil
}
