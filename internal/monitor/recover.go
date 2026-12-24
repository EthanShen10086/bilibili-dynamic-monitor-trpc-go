package monitor

import (
	"log/slog"
	"runtime/debug"
)

// RecoverAndLog swallows a panic in a background goroutine and records it with
// its stack, so an isolated failure cannot silently kill that loop or take down
// the whole monitor process.
func RecoverAndLog(component string) {
	recoverAndLog(component)
}

func recoverAndLog(component string) {
	if p := recover(); p != nil {
		slog.Error("goroutine_panicked", "component", component, "panic", RedactSecrets(panicString(p)), "stack", string(debug.Stack()))
	}
}

func panicString(v any) string {
	switch t := v.(type) {
	case string:
		return t
	case error:
		return t.Error()
	}
	return "non-string panic value"
}
