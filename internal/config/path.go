package config

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// Path 返回配置文件绝对路径。优先级：显式参数、TCT_CONFIG、XDG_CONFIG_HOME、~/.config。
func Path(explicit string) (string, error) {
	candidate := strings.TrimSpace(explicit)
	if candidate == "" {
		candidate = strings.TrimSpace(os.Getenv("TCT_CONFIG"))
	}
	if candidate == "" {
		if xdg := strings.TrimSpace(os.Getenv("XDG_CONFIG_HOME")); xdg != "" {
			candidate = filepath.Join(xdg, "tct", "config.json")
		} else {
			home, err := os.UserHomeDir()
			if err != nil {
				return "", newError("CONFIG_PATH_UNAVAILABLE", fmt.Sprintf("无法确定用户主目录：%v", err), err)
			}
			candidate = filepath.Join(home, ".config", "tct", "config.json")
		}
	}
	if candidate == "~" || strings.HasPrefix(candidate, "~/") || strings.HasPrefix(candidate, `~\`) {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", newError("CONFIG_PATH_UNAVAILABLE", fmt.Sprintf("无法展开 %s 中的用户主目录：%v", candidate, err), err)
		}
		if candidate == "~" {
			candidate = home
		} else {
			candidate = filepath.Join(home, candidate[2:])
		}
	}
	absolute, err := filepath.Abs(candidate)
	if err != nil {
		return "", newError("CONFIG_PATH_INVALID", fmt.Sprintf("配置文件路径 %s 无效：%v", candidate, err), err)
	}
	return absolute, nil
}
