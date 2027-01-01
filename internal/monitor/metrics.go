package monitor

import "time"

// Metrics records bounded-cardinality business, risk-control, and delivery telemetry.
// Implementations must be safe for concurrent use.
type Metrics interface {
	ObservePublishToPush(kind, event string, d time.Duration)
	ObservePollDuration(d time.Duration)
	ObserveBiliAPI(endpoint, outcome string, d time.Duration)
	IncBiliRiskEvent(endpoint, code string)
	SetBiliRiskBackoff(d time.Duration)
	SetAdaptiveInterval(d time.Duration)
	SetPolicyAdvisory(reason string, active bool)
	ObserveFeishu(op, outcome string, d time.Duration)
	IncImageCache(result string)
	IncAuthFallback(result string)
	SetSessDataStatus(status int)
	IncSessDataRefresh(result string)
}

func normalizePostKind(p post) string {
	switch p.Kind {
	case postKindForward:
		return "forward"
	case "video":
		return "video"
	case "article":
		return "article"
	case "live":
		return "live"
	case "opus":
		return "opus"
	}
	if p.Video {
		return "video"
	}
	if p.Kind != "" {
		return "other"
	}
	return "opus"
}
