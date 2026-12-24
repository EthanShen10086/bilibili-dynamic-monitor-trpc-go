package monitor

import (
	"io"
	"log/slog"
)

func logClose(err error) {
	if err != nil {
		slog.Error("close_failed", "error", RedactSecrets(err.Error()))
	}
}

func closeBody(body io.Closer) {
	if body == nil {
		return
	}
	logClose(body.Close())
}
