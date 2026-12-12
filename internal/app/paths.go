package app

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
)

type paths struct {
	StateDir    string
	StateFile   string
	ProxyStatus string
	ProxyLog    string
	KnownHosts  string
}

func resolvePaths(configured string) (paths, error) {
	directory := configured
	if directory == "" {
		directory = os.Getenv("TCT_STATE_DIR")
	}
	if directory == "" {
		if xdg := os.Getenv("XDG_STATE_HOME"); xdg != "" {
			directory = filepath.Join(xdg, "tct")
		} else {
			home, err := os.UserHomeDir()
			if err != nil {
				return paths{}, fail("HOME_UNAVAILABLE", "无法确定用户主目录：%v", err)
			}
			directory = filepath.Join(home, ".local", "state", "tct")
		}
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
	}, nil
}

func ensureStateDir(path string) error {
	if err := os.MkdirAll(path, 0o700); err != nil {
		return fail("STATE_DIR_CREATE_FAILED", "无法创建状态目录 %s：%v", path, err)
	}
	if err := os.Chmod(path, 0o700); err != nil {
		return fail("STATE_DIR_PERMISSIONS_FAILED", "无法设置状态目录权限 %s：%v", path, err)
	}
	return nil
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
