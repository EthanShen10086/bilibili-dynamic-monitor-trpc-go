package monitor

import (
	"strconv"
	"strings"
)

// ParseLaunchctlPID reads pid from `launchctl print` output.
func ParseLaunchctlPID(out string) (int, error) {
	for _, line := range strings.Split(out, "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "pid = ") {
			return strconv.Atoi(strings.TrimPrefix(line, "pid = "))
		}
	}
	return 0, nil
}
