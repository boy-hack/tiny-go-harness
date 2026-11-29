//go:build !windows

package main

import (
	"os"
	"strconv"
	"strings"
	"syscall"
	"time"
)

func peakRSS() uint64 {
	data, err := os.ReadFile("/proc/self/status")
	if err == nil {
		for _, line := range strings.Split(string(data), "\n") {
			if strings.HasPrefix(line, "VmHWM:") {
				fields := strings.Fields(line)
				if len(fields) >= 2 {
					value, _ := strconv.ParseUint(fields[1], 10, 64)
					return value * 1024
				}
			}
		}
	}
	var usage syscall.Rusage
	if syscall.Getrusage(syscall.RUSAGE_SELF, &usage) == nil {
		return uint64(usage.Maxrss) * 1024
	}
	return 0
}

func processCPUMilliseconds(_ time.Duration) int64 {
	var usage syscall.Rusage
	if syscall.Getrusage(syscall.RUSAGE_SELF, &usage) != nil {
		return 0
	}
	return usage.Utime.Nano()/1e6 + usage.Stime.Nano()/1e6
}
