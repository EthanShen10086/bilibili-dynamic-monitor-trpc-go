package observability

import "github.com/EthanShen10086/bilibili-common-go/procutil"

func processRSSBytes() float64 {
	return float64(procutil.ProcessRSSBytes())
}
