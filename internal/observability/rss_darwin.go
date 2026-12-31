//go:build darwin

package observability

import (
	"runtime"
	"syscall"
)

func processRSSBytes() float64 {
	var ru syscall.Rusage
	if err := syscall.Getrusage(syscall.RUSAGE_SELF, &ru); err == nil && ru.Maxrss > 0 {
		// On Darwin, rusage.Maxrss is reported in bytes.
		return float64(ru.Maxrss)
	}
	var ms runtime.MemStats
	runtime.ReadMemStats(&ms)
	return float64(ms.Sys)
}
