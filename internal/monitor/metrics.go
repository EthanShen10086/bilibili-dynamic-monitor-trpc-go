package monitor

import (
	"errors"
	"strings"
	"time"

	"github.com/EthanShen10086/bilibili-common-go/biliutil"
)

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
	IncDelivery(kind, status string)
	ObserveOutboxDeliveryDuration(kind string, d time.Duration)
	SetOutboxDepth(state string, count int)
	SetBlindSpotSeconds(seconds float64)
	IncPoll(source, outcome string)
	SetMQConnected(connected bool)
	IncMQMessage(direction, status string)
}

func classifyPollOutcome(err error) string {
	if err == nil {
		return "ok"
	}
	if isEmptyFeedError(err) {
		return "empty_feed"
	}
	var be *biliError
	if errors.As(err, &be) {
		if be.Kind == "risk_control" || be.Kind == "rate_limit" || biliutil.IsRiskControl(0, be.Code) || biliutil.IsRiskControl(be.Code, 0) {
			return "risk_control"
		}
	}
	msg := strings.ToLower(err.Error())
	if strings.Contains(msg, "-352") || strings.Contains(msg, "412") || strings.Contains(msg, "风控") {
		return "risk_control"
	}
	return "error"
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
