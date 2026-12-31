//go:build darwin

package monitor

import (
	"os/exec"
	"strconv"
)

func launchServiceTarget() string {
	return domain() + "/" + serviceLabel
}

func serviceLoaded() bool {
	cmd := exec.Command("launchctl", "print", launchServiceTarget())
	return cmd.Run() == nil
}

func launchdManagerPID() (int, string, error) {
	cmd := exec.Command("launchctl", "print", launchServiceTarget())
	out, err := cmd.CombinedOutput()
	if err != nil {
		return 0, "未加载", nil
	}
	pid, perr := ParseLaunchctlPID(string(out))
	if perr != nil {
		return 0, "已加载", perr
	}
	if pid <= 0 {
		return 0, "已加载", nil
	}
	return pid, "已加载", nil
}

func serviceManagerLine() string {
	pid, state, err := launchdManagerPID()
	if err != nil {
		return "launchd 任务：" + state
	}
	if state == "未加载" {
		return "launchd 任务：未加载"
	}
	if pid > 0 {
		return "launchd 任务：已加载（pid " + strconv.Itoa(pid) + "）"
	}
	return "launchd 任务：已加载"
}
