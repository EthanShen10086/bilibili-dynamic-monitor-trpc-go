//go:build !darwin

package monitor

func serviceManagerLine() string {
	return ""
}
