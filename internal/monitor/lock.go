package monitor

import (
	"fmt"
	"os"
	"path/filepath"
	"syscall"
)

// InstanceLock is an exclusive lock on one data directory.
type InstanceLock struct {
	f *os.File
}

// AcquireInstanceLock keeps a second sender from using the same data directory.
func AcquireInstanceLock(dir string) (*InstanceLock, error) {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(filepath.Join(dir, "monitor.lock"), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, fmt.Errorf("无法创建实例锁: %w", err)
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		logClose(f.Close())
		return nil, fmt.Errorf("已有发送进程占用数据目录，拒绝启动，避免重复发送")
	}
	return &InstanceLock{f: f}, nil
}

func (l *InstanceLock) Close() error {
	if l == nil || l.f == nil {
		return nil
	}
	if err := syscall.Flock(int(l.f.Fd()), syscall.LOCK_UN); err != nil {
		logClose(err)
	}
	err := l.f.Close()
	l.f = nil
	return err
}

func withSendLock(root string, fn func() error) error {
	lock, err := AcquireInstanceLock(filepath.Join(root, "var"))
	if err != nil {
		return err
	}
	defer func() { logClose(lock.Close()) }()
	return fn()
}
