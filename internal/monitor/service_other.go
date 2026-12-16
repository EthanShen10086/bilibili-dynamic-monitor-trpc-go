//go:build !darwin

package monitor

import "fmt"

func Service(root, action string) error {
	switch action {
	case "install", "start":
		return fmt.Errorf("云主机用 deploy/cloud/compose.yaml，或用 systemd 运行 dist 里的 linux 二进制: monitor --root <目录> run")
	case "stop":
		return fmt.Errorf("在 compose 目录执行 docker compose stop")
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
