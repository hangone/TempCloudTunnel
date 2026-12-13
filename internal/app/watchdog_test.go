package app

import (
	"os"
	"path/filepath"
	"testing"
)

func TestWatchdogRecordRoundTrip(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "watchdog.pid")
	content := "4321\n2026-12-13T10:00:00Z\ntoken-1\n/credentials.json\n"
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatalf("写入 watchdog 记录失败：%v", err)
	}
	record := readWatchdogRecord(path)
	if record.PID != 4321 {
		t.Fatalf("PID = %d", record.PID)
	}
	if record.ExpiresAt != "2026-12-13T10:00:00Z" {
		t.Fatalf("到期时间 = %q", record.ExpiresAt)
	}
	if record.Token != "token-1" || record.Credential != "/credentials.json" {
		t.Fatalf("记录字段 = %#v", record)
	}
	if !watchdogOwnsRecord(path, 4321) {
		t.Fatal("记录归属判断失败")
	}
	if watchdogOwnsRecord(path, 9999) {
		t.Fatal("错误 PID 被判断为记录归属者")
	}
	removeOwnWatchdogRecord(path, 9999)
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("非归属进程删除了记录：%v", err)
	}
	removeOwnWatchdogRecord(path, 4321)
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("归属进程未删除记录：%v", err)
	}
}

func TestWatchdogStatusWithoutRecord(t *testing.T) {
	root := t.TempDir()
	filePaths, err := resolvePaths(root)
	if err != nil {
		t.Fatalf("resolvePaths: %v", err)
	}
	status := watchdogStatus(filePaths)
	if status["enabled"] != false {
		t.Fatalf("空状态 watchdog = %#v", status)
	}
}

func TestProcessAliveRejectsInvalidPID(t *testing.T) {
	if processAlive(0) || processAlive(-1) {
		t.Fatal("无效 PID 被判断为存活")
	}
}
