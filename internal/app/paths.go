package app

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

type paths struct {
	StateDir    string
	StateFile   string
	ProxyStatus string
	ProxyLog    string
	KnownHosts  string
	WatchdogPID string
}

func resolvePaths(configured string) (paths, error) {
	directory := strings.TrimSpace(configured)
	if directory == "" {
		directory = strings.TrimSpace(os.Getenv("TCT_STATE_DIR"))
	}
	if directory == "" {
		if xdg := strings.TrimSpace(os.Getenv("XDG_STATE_HOME")); xdg != "" {
			directory = filepath.Join(xdg, "tct")
		} else {
			home, err := os.UserHomeDir()
			if err != nil {
				return paths{}, fail("HOME_UNAVAILABLE", "无法确定用户主目录：%v", err)
			}
			directory = filepath.Join(home, ".local", "state", "tct")
		}
	}
	if expanded, err := expandPath(directory); err == nil {
		directory = expanded
	}
	absolute, err := filepath.Abs(directory)
	if err != nil {
		return paths{}, fail("STATE_DIR_INVALID", "状态目录路径无效：%v", err)
	}
	return paths{
		StateDir:    absolute,
		StateFile:   filepath.Join(absolute, "state.json"),
		ProxyStatus: filepath.Join(absolute, "proxy-status.json"),
		ProxyLog:    filepath.Join(absolute, "proxy.log"),
		KnownHosts:  filepath.Join(absolute, "known_hosts"),
		WatchdogPID: filepath.Join(absolute, "watchdog.pid"),
	}, nil
}

func ensureStateDir(path string) error {
	created, err := mkdirPrivate(path)
	if err != nil {
		return fail("STATE_DIR_CREATE_FAILED", "无法创建状态目录 %s：%v", path, err)
	}
	if created {
		if err := os.Chmod(path, 0o700); err != nil {
			return fail("STATE_DIR_PERMISSIONS_FAILED", "无法设置状态目录权限 %s：%v", path, err)
		}
		return nil
	}
	info, err := os.Stat(path)
	if err != nil {
		return fail("STATE_DIR_CREATE_FAILED", "无法读取状态目录 %s：%v", path, err)
	}
	if runtime.GOOS != "windows" && info.Mode().Perm()&0o077 != 0 {
		return fail(
			"STATE_DIR_PERMISSIONS_FAILED",
			"状态目录 %s 的权限是 %04o，组和其他用户可访问，请运行 chmod 700 %s 修正。",
			path,
			info.Mode().Perm(),
			path,
		)
	}
	return nil
}

func mkdirPrivate(path string) (bool, error) {
	info, err := os.Stat(path)
	if err == nil {
		if !info.IsDir() {
			return false, fmt.Errorf("%s 不是目录", path)
		}
		return false, nil
	}
	if !errors.Is(err, fs.ErrNotExist) {
		return false, err
	}
	if err := os.MkdirAll(path, 0o700); err != nil {
		return false, err
	}
	return true, nil
}

func fileExists(path string) bool {
	info, err := os.Stat(path)
	return err == nil && !info.IsDir()
}

func removeIfExists(path string) error {
	err := os.Remove(path)
	if err == nil || errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	return err
}
