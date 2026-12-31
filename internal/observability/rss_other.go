//go:build !darwin && !linux

package observability

import "runtime"

func processRSSBytes() float64 {
	var ms runtime.MemStats
	runtime.ReadMemStats(&ms)
	return float64(ms.Sys)
}
