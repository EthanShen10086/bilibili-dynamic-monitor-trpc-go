package monitor

import (
	commonredact "github.com/EthanShen10086/bilibili-common-go/redact"
)

// RedactSecrets masks cookies, webhook URLs, bearer/basic credentials, tokens,
// app secrets and API keys in arbitrary log or status text.
func RedactSecrets(s string) string {
	return commonredact.RedactText(s)
}

// RedactURL masks webhook URLs, URL userinfo, and sensitive query parameters.
func RedactURL(raw string) string {
	return commonredact.RedactURL(raw)
}

func safeLogReason(err error) string {
	return commonredact.RedactError(err)
}

func safeLogString(s string) string {
	return commonredact.RedactText(s)
}

// sanitizeDetails recursively redacts strings inside structured event details.
func sanitizeDetails(v any) any {
	return commonredact.SanitizeDetails(v)
}

func redactStatus(s *Status) {
	if s == nil {
		return
	}
	s.LastError = RedactSecrets(s.LastError)
	s.LastText = RedactSecrets(s.LastText)
	s.Pinned = RedactSecrets(s.Pinned)
}
