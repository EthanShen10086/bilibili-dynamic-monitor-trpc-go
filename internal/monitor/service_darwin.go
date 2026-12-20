//go:build darwin

package monitor

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
)

const serviceLabel = "com.ethanshen.bilibili-dynamic-monitor"

func Service(root, action string) error {
	switch action {
	case "install":
		return installService(root)
	case "start":
		return launchctl("kickstart", "-k", domain()+"/"+serviceLabel)
	case "stop":
		return launchctl("bootout", domain()+"/"+serviceLabel)
	case "health":
		text, err := ReadStatusText(root)
		if err != nil {
			return err
		}
		fmt.Println(text)
		return nil
	default:
		return fmt.Errorf("用法: service install|start|stop|health")
	}
}

func domain() string {
	return "gui/" + strconv.Itoa(os.Getuid())
}

func plistPath() string {
	home, _ := os.UserHomeDir()
	return filepath.Join(home, "Library", "LaunchAgents", serviceLabel+".plist")
}

func installService(root string) error {
	abs, err := filepath.Abs(root)
	if err != nil {
		return err
	}
	root = abs
	bin := filepath.Join(root, "dist", "monitor")
	if _, err := os.Stat(bin); err != nil {
		return fmt.Errorf("先在仓库根目录执行 make build")
	}
	if err := os.MkdirAll(filepath.Dir(plistPath()), 0o755); err != nil {
		return err
	}
	logDir := filepath.Join(root, "var")
	if err := os.MkdirAll(logDir, 0o755); err != nil {
		return err
	}
	plist := fmt.Sprintf(`<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
  <key>Label</key><string>%s</string>
  <key>ProgramArguments</key>
  <array>
    <string>%s</string>
    <string>--root</string>
    <string>%s</string>
    <string>run</string>
  </array>
  <key>WorkingDirectory</key><string>%s</string>
  <key>RunAtLoad</key><true/>
  <key>KeepAlive</key><true/>
  <key>StandardOutPath</key><string>%s</string>
  <key>StandardErrorPath</key><string>%s</string>
</dict>
</plist>
`, serviceLabel, bin, root, root, filepath.Join(logDir, "monitor.log"), filepath.Join(logDir, "monitor.err.log"))
	if err := os.WriteFile(plistPath(), []byte(plist), 0o644); err != nil {
		return err
	}
	_ = launchctl("bootout", domain()+"/"+serviceLabel)
	if err := launchctl("bootstrap", domain(), plistPath()); err != nil {
		return err
	}
	fmt.Println("已安装并启动。状态: ./bin/monitor service health")
	return nil
}

func launchctl(args ...string) error {
	out, err := exec.Command("launchctl", args...).CombinedOutput()
	if err != nil {
		if len(out) > 0 {
			return fmt.Errorf("%s", string(out))
		}
		return err
	}
	return nil
}
