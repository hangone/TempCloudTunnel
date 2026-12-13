package config

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func setHome(t *testing.T, home string) {
	t.Helper()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("TCT_CONFIG", "")
	t.Setenv("XDG_CONFIG_HOME", "")
}

func TestPathPriority(t *testing.T) {
	home := t.TempDir()
	setHome(t, home)
	xdg := filepath.Join(home, "xdg")
	t.Setenv("XDG_CONFIG_HOME", xdg)

	defaultPath, err := Path("")
	if err != nil {
		t.Fatalf("默认路径出错：%v", err)
	}
	if want := filepath.Join(xdg, "tct", "config.json"); defaultPath != want {
		t.Fatalf("XDG 路径 = %q，期望 %q", defaultPath, want)
	}

	fromEnv := filepath.Join(home, "env", "config.json")
	t.Setenv("TCT_CONFIG", fromEnv)
	envPath, err := Path("")
	if err != nil {
		t.Fatalf("环境变量路径出错：%v", err)
	}
	if envPath != fromEnv {
		t.Fatalf("环境变量路径 = %q，期望 %q", envPath, fromEnv)
	}

	explicit := filepath.Join(home, "explicit.json")
	explicitPath, err := Path(explicit)
	if err != nil {
		t.Fatalf("显式路径出错：%v", err)
	}
	if explicitPath != explicit {
		t.Fatalf("显式路径 = %q，期望 %q", explicitPath, explicit)
	}
}

func TestPathHomeFallback(t *testing.T) {
	home := t.TempDir()
	setHome(t, home)
	path, err := Path("")
	if err != nil {
		t.Fatalf("主目录路径出错：%v", err)
	}
	if want := filepath.Join(home, ".config", "tct", "config.json"); path != want {
		t.Fatalf("主目录路径 = %q，期望 %q", path, want)
	}
}

func TestPathExpandsTilde(t *testing.T) {
	home := t.TempDir()
	setHome(t, home)
	path, err := Path("~/custom/tct.json")
	if err != nil {
		t.Fatalf("展开 ~ 出错：%v", err)
	}
	if want := filepath.Join(home, "custom", "tct.json"); path != want {
		t.Fatalf("展开结果 = %q，期望 %q", path, want)
	}
}

func TestPathReturnsAbsolute(t *testing.T) {
	setHome(t, t.TempDir())
	working, err := os.Getwd()
	if err != nil {
		t.Fatalf("读取工作目录失败：%v", err)
	}
	path, err := Path("relative/config.json")
	if err != nil {
		t.Fatalf("相对路径出错：%v", err)
	}
	if !filepath.IsAbs(path) {
		t.Fatalf("路径 %q 不是绝对路径", path)
	}
	if want := filepath.Join(working, "relative", "config.json"); path != want {
		t.Fatalf("相对路径 = %q，期望 %q", path, want)
	}
}

func TestPathSurfacesCode(t *testing.T) {
	t.Setenv("TCT_CONFIG", "")
	t.Setenv("XDG_CONFIG_HOME", "")
	t.Setenv("HOME", "")
	t.Setenv("USERPROFILE", "")
	_, err := Path("")
	if err == nil {
		t.Skip("当前平台仍能从系统查询主目录")
	}
	var configErr *Error
	if !errors.As(err, &configErr) {
		t.Fatalf("错误类型 = %T，期望 *Error", err)
	}
}
