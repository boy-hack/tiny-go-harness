//go:build windows

package main

import (
	"syscall"
	"time"
	"unsafe"
)

type processMemoryCounters struct {
	Cb                         uint32
	PageFaultCount             uint32
	PeakWorkingSetSize         uintptr
	WorkingSetSize             uintptr
	QuotaPeakPagedPoolUsage    uintptr
	QuotaPagedPoolUsage        uintptr
	QuotaPeakNonPagedPoolUsage uintptr
	QuotaNonPagedPoolUsage     uintptr
	PagefileUsage              uintptr
	PeakPagefileUsage          uintptr
}

var getProcessMemoryInfo = syscall.NewLazyDLL("psapi.dll").NewProc("GetProcessMemoryInfo")

func peakRSS() uint64 {
	process, err := syscall.GetCurrentProcess()
	if err != nil {
		return 0
	}
	memory := processMemoryCounters{Cb: uint32(unsafe.Sizeof(processMemoryCounters{}))}
	result, _, _ := getProcessMemoryInfo.Call(uintptr(process), uintptr(unsafe.Pointer(&memory)), uintptr(memory.Cb))
	if result == 0 {
		return 0
	}
	return uint64(memory.PeakWorkingSetSize)
}

func processCPUMilliseconds(_ time.Duration) int64 {
	return 0
}
