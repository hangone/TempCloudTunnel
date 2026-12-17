package config

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeFile(t *testing.T, path string, content string, mode os.FileMode) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatalf("创建目录失败：%v", err)
	}
	if err := os.Chmod(filepath.Dir(path), 0o700); err != nil {
		t.Fatalf("设置目录权限失败：%v", err)
	}
	if err := os.WriteFile(path, []byte(content), mode); err != nil {
		t.Fatalf("写入文件失败：%v", err)
	}
	if err := os.Chmod(path, mode); err != nil {
		t.Fatalf("设置权限失败：%v", err)
	}
}

func privateDir(t *testing.T) string {
	t.Helper()
	directory := t.TempDir()
	if err := os.Chmod(directory, 0o700); err != nil {
		t.Fatalf("设置目录权限失败：%v", err)
	}
	return directory
}

func requireCode(t *testing.T, err error, code string) {
	t.Helper()
	if err == nil {
		t.Fatalf("期望错误码 %s，实际没有错误", code)
	}
	var configErr *Error
	if !errors.As(err, &configErr) {
		t.Fatalf("错误类型 = %T，期望 *Error", err)
	}
	if configErr.Code != code {
		t.Fatalf("错误码 = %s，期望 %s，消息：%s", configErr.Code, code, configErr.Message)
	}
	if configErr.Message == "" {
		t.Fatalf("错误 %s 缺少消息", code)
	}
}

func TestDefault(t *testing.T) {
	cfg := Default()
	want := Config{
		Version:    1,
		Name:       "TempCloudTunnel",
		ListenHost: "127.0.0.1",
		ListenPort: 1080,
		SSHUser:    "ubuntu",
		SSHPort:    22,
		Bandwidth:  10,
		Output:     "auto",
		Color:      "auto",
	}
	if cfg != want {
		t.Fatalf("默认配置 = %+v，期望 %+v", cfg, want)
	}
}

func TestLoadMissingFileReturnsDefault(t *testing.T) {
	setHome(t, t.TempDir())
	path := filepath.Join(t.TempDir(), "config.json")
	cfg, err := Load(path)
	if err != nil {
		t.Fatalf("缺文件时出错：%v", err)
	}
	if cfg != Default() {
		t.Fatalf("缺文件时返回 %+v，期望默认配置", cfg)
	}
}

func TestLoadMergesDefaults(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	writeFile(t, path, `{"version":1,"region":"ap-shanghai","listen_port":2080}`, 0o600)
	cfg, err := Load(path)
	if err != nil {
		t.Fatalf("加载出错：%v", err)
	}
	if cfg.Region != "ap-shanghai" || cfg.ListenPort != 2080 {
		t.Fatalf("文件字段未生效：%+v", cfg)
	}
	if cfg.SSHUser != "ubuntu" || cfg.Color != "auto" || cfg.Bandwidth != 10 {
		t.Fatalf("缺失字段未保留默认值：%+v", cfg)
	}
}

func TestLoadRejectsLoosePermissions(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	writeFile(t, path, `{"version":1}`, 0o644)
	_, err := Load(path)
	requireCode(t, err, "CONFIG_FILE_PERMISSIONS")
}

func TestLoadRejectsGroupWritable(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	writeFile(t, path, `{"version":1}`, 0o620)
	_, err := Load(path)
	requireCode(t, err, "CONFIG_FILE_PERMISSIONS")
}

func TestLoadRejectsDirectory(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	if err := os.MkdirAll(path, 0o700); err != nil {
		t.Fatalf("创建目录失败：%v", err)
	}
	_, err := Load(path)
	requireCode(t, err, "CONFIG_FILE_NOT_REGULAR")
}

func TestLoadRejectsSymlink(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "target.json")
	writeFile(t, target, `{"version":1}`, 0o600)
	path := filepath.Join(dir, "config.json")
	if err := os.Symlink(target, path); err != nil {
		t.Skipf("当前平台无法创建符号链接：%v", err)
	}
	_, err := Load(path)
	requireCode(t, err, "CONFIG_FILE_NOT_REGULAR")
}

func TestLoadRejectsInvalidJSON(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	writeFile(t, path, `{"version":1,`, 0o600)
	_, err := Load(path)
	requireCode(t, err, "CONFIG_JSON_INVALID")
}

func TestLoadRejectsUnsupportedVersion(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	writeFile(t, path, `{"version":2}`, 0o600)
	_, err := Load(path)
	requireCode(t, err, "CONFIG_VERSION_UNSUPPORTED")
}

func TestLoadRejectsWrongFieldType(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	writeFile(t, path, `{"version":1,"listen_port":"1080"}`, 0o600)
	_, err := Load(path)
	requireCode(t, err, "CONFIG_JSON_INVALID")
}

func TestLoadRejectsUnknownField(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	writeFile(t, path, `{"version":1,"max_hourlyy":0.01}`, 0o600)
	_, err := Load(path)
	requireCode(t, err, "CONFIG_JSON_INVALID")
	if !strings.Contains(err.Error(), "max_hourlyy") {
		t.Fatalf("错误信息未指出未知键：%s", err.Error())
	}
}

func TestLoadRejectsTrailingContent(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	writeFile(t, path, `{"version":1}{"version":1}`, 0o600)
	_, err := Load(path)
	requireCode(t, err, "CONFIG_JSON_INVALID")
}

func TestLoadRejectsOutOfRangeValues(t *testing.T) {
	cases := []struct {
		name    string
		content string
	}{
		{"带宽越界", `{"version":1,"bandwidth_mbps":9999}`},
		{"带宽为零", `{"version":1,"bandwidth_mbps":0}`},
		{"负价格", `{"version":1,"max_hourly":-5}`},
		{"监听端口越界", `{"version":1,"listen_port":70000}`},
		{"输出格式非法", `{"version":1,"output":"yaml"}`},
		{"监听地址非回环", `{"version":1,"listen_host":"0.0.0.0"}`},
		{"超长 TTL", `{"version":1,"ttl":"soon"}`},
		{"地域格式非法", `{"version":1,"region":"ap_guangzhou"}`},
		{"地域包含大写", `{"version":1,"region":"AP-Guangzhou"}`},
		{"名称过长", `{"version":1,"name":"` + strings.Repeat("a", 113) + `"}`},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "config.json")
			writeFile(t, path, testCase.content, 0o600)
			_, err := Load(path)
			requireCode(t, err, "CONFIG_VALUE_INVALID")
			if !strings.Contains(err.Error(), path) {
				t.Fatalf("错误信息未包含路径：%s", err.Error())
			}
		})
	}
}

func TestLoadAcceptsLoopbackHosts(t *testing.T) {
	for _, host := range []string{"127.0.0.1", "::1"} {
		t.Run(host, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "config.json")
			writeFile(t, path, `{"version":1,"listen_host":"`+host+`"}`, 0o600)
			cfg, err := Load(path)
			if err != nil {
				t.Fatalf("回环地址被拒绝：%v", err)
			}
			if cfg.ListenHost != host {
				t.Fatalf("listen_host = %q，期望 %q", cfg.ListenHost, host)
			}
		})
	}
}

func TestSaveLoadZeroValues(t *testing.T) {
	path := filepath.Join(privateDir(t), "config.json")
	cfg := Default()
	cfg.Name = ""
	cfg.Region = ""
	cfg.MaxHourly = 0
	if err := Save(path, cfg); err != nil {
		t.Fatalf("保存出错：%v", err)
	}
	loaded, err := Load(path)
	if err != nil {
		t.Fatalf("加载出错：%v", err)
	}
	if loaded.Name != "" {
		t.Fatalf("name 往返后 = %q，期望空字符串", loaded.Name)
	}
	if loaded != cfg {
		t.Fatalf("零值往返结果 = %+v，期望 %+v", loaded, cfg)
	}
}

func TestSaveWritesNameAndBandwidthAlways(t *testing.T) {
	path := filepath.Join(privateDir(t), "config.json")
	cfg := Default()
	cfg.Name = ""
	cfg.Bandwidth = 1
	if err := Save(path, cfg); err != nil {
		t.Fatalf("保存出错：%v", err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("读取出错：%v", err)
	}
	var decoded map[string]any
	if err := json.Unmarshal(data, &decoded); err != nil {
		t.Fatalf("解析出错：%v", err)
	}
	if _, ok := decoded["name"]; !ok {
		t.Fatalf("配置文件缺少 name 键：%s", data)
	}
	if _, ok := decoded["bandwidth_mbps"]; !ok {
		t.Fatalf("配置文件缺少 bandwidth_mbps 键：%s", data)
	}
}

func TestSaveLoadRoundTrip(t *testing.T) {
	path := filepath.Join(t.TempDir(), "nested", "config.json")
	cfg := Default()
	cfg.Region = "ap-guangzhou"
	cfg.MaxHourly = 0.085
	cfg.Name = "lab"
	cfg.ListenHost = "127.0.0.1"
	cfg.ListenPort = 2080
	cfg.SSHUser = "root"
	cfg.SSHPort = 2200
	cfg.TTL = "2h"
	cfg.Bandwidth = 50
	cfg.Output = "text"
	cfg.Color = "never"
	if err := Save(path, cfg); err != nil {
		t.Fatalf("保存出错：%v", err)
	}
	loaded, err := Load(path)
	if err != nil {
		t.Fatalf("加载出错：%v", err)
	}
	if loaded != cfg {
		t.Fatalf("往返结果 = %+v，期望 %+v", loaded, cfg)
	}
}

func TestSaveForcesVersionOne(t *testing.T) {
	path := filepath.Join(privateDir(t), "config.json")
	cfg := Default()
	cfg.Version = 7
	if err := Save(path, cfg); err != nil {
		t.Fatalf("保存出错：%v", err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("读取出错：%v", err)
	}
	var decoded map[string]any
	if err := json.Unmarshal(data, &decoded); err != nil {
		t.Fatalf("解析出错：%v", err)
	}
	if decoded["version"] != float64(1) {
		t.Fatalf("版本 = %v，期望 1", decoded["version"])
	}
}

func TestSavePermissions(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "tct", "config.json")
	if err := Save(path, Default()); err != nil {
		t.Fatalf("保存出错：%v", err)
	}
	fileInfo, err := os.Stat(path)
	if err != nil {
		t.Fatalf("读取文件状态失败：%v", err)
	}
	if mode := fileInfo.Mode().Perm(); mode != 0o600 {
		t.Fatalf("文件权限 = %04o，期望 0600", mode)
	}
	dirInfo, err := os.Stat(filepath.Dir(path))
	if err != nil {
		t.Fatalf("读取目录状态失败：%v", err)
	}
	if mode := dirInfo.Mode().Perm(); mode != 0o700 {
		t.Fatalf("目录权限 = %04o，期望 0700", mode)
	}
}

func TestSaveRejectsLooseExistingDirectoryPermissions(t *testing.T) {
	directory := filepath.Join(t.TempDir(), "tct")
	if err := os.MkdirAll(directory, 0o755); err != nil {
		t.Fatalf("创建目录失败：%v", err)
	}
	path := filepath.Join(directory, "config.json")
	err := Save(path, Default())
	requireCode(t, err, "CONFIG_DIRECTORY_PERMISSIONS")
	info, err := os.Stat(directory)
	if err != nil {
		t.Fatalf("读取目录状态失败：%v", err)
	}
	if mode := info.Mode().Perm(); mode != 0o755 {
		t.Fatalf("已存在目录的权限 = %04o，期望保持 0755", mode)
	}
}

func TestLoadRejectsLooseDirectoryPermissions(t *testing.T) {
	directory := filepath.Join(t.TempDir(), "tct")
	if err := os.MkdirAll(directory, 0o755); err != nil {
		t.Fatalf("创建目录失败：%v", err)
	}
	path := filepath.Join(directory, "config.json")
	if err := os.WriteFile(path, []byte(`{"version":1}`), 0o600); err != nil {
		t.Fatalf("写入配置失败：%v", err)
	}
	if err := os.Chmod(path, 0o600); err != nil {
		t.Fatalf("设置权限失败：%v", err)
	}
	_, err := Load(path)
	requireCode(t, err, "CONFIG_DIRECTORY_PERMISSIONS")
}

func TestSaveLeavesNoTempFiles(t *testing.T) {
	directory := filepath.Join(t.TempDir(), "tct")
	path := filepath.Join(directory, "config.json")
	for i := 0; i < 3; i++ {
		if err := Save(path, Default()); err != nil {
			t.Fatalf("第 %d 次保存出错：%v", i+1, err)
		}
	}
	entries, err := os.ReadDir(directory)
	if err != nil {
		t.Fatalf("读取目录失败：%v", err)
	}
	if len(entries) != 1 || entries[0].Name() != "config.json" {
		names := make([]string, 0, len(entries))
		for _, entry := range entries {
			names = append(names, entry.Name())
		}
		t.Fatalf("目录内容 = %v，期望只有 config.json", names)
	}
}

func TestSaveRejectsInvalidValues(t *testing.T) {
	cases := []struct {
		name   string
		mutate func(*Config)
	}{
		{"非法 output", func(cfg *Config) { cfg.Output = "yaml" }},
		{"空 output", func(cfg *Config) { cfg.Output = "" }},
		{"非法 color", func(cfg *Config) { cfg.Color = "sometimes" }},
		{"listen_port 太小", func(cfg *Config) { cfg.ListenPort = 0 }},
		{"listen_port 太大", func(cfg *Config) { cfg.ListenPort = 65536 }},
		{"ssh_port 越界", func(cfg *Config) { cfg.SSHPort = -1 }},
		{"max_hourly 负数", func(cfg *Config) { cfg.MaxHourly = -0.01 }},
		{"bandwidth 为零", func(cfg *Config) { cfg.Bandwidth = 0 }},
		{"bandwidth 太小", func(cfg *Config) { cfg.Bandwidth = -1 }},
		{"bandwidth 太大", func(cfg *Config) { cfg.Bandwidth = 201 }},
		{"region 非法", func(cfg *Config) { cfg.Region = "ap_guangzhou" }},
		{"name 过长", func(cfg *Config) { cfg.Name = strings.Repeat("a", 113) }},
		{"ttl 非法", func(cfg *Config) { cfg.TTL = "soon" }},
		{"ttl 为零", func(cfg *Config) { cfg.TTL = "0s" }},
		{"ttl 为负", func(cfg *Config) { cfg.TTL = "-5m" }},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			path := filepath.Join(privateDir(t), "config.json")
			cfg := Default()
			testCase.mutate(&cfg)
			err := Save(path, cfg)
			requireCode(t, err, "CONFIG_VALUE_INVALID")
			if _, statErr := os.Stat(path); !errors.Is(statErr, os.ErrNotExist) {
				t.Fatalf("校验失败时仍写入了文件：%v", statErr)
			}
		})
	}
}

func TestSaveAcceptsBoundaries(t *testing.T) {
	cases := []struct {
		name   string
		mutate func(*Config)
	}{
		{"bandwidth 为 1", func(cfg *Config) { cfg.Bandwidth = 1 }},
		{"bandwidth 为 200", func(cfg *Config) { cfg.Bandwidth = 200 }},
		{"region 为空", func(cfg *Config) { cfg.Region = "" }},
		{"region 标准值", func(cfg *Config) { cfg.Region = "ap-guangzhou" }},
		{"name 带前缀恰好 128", func(cfg *Config) { cfg.Name = "TempCloudTunnel-" + strings.Repeat("a", 112) }},
		{"name 不带前缀恰好 128", func(cfg *Config) { cfg.Name = strings.Repeat("a", 112) }},
		{"端口下限", func(cfg *Config) { cfg.ListenPort = 1; cfg.SSHPort = 1 }},
		{"端口上限", func(cfg *Config) { cfg.ListenPort = 65535; cfg.SSHPort = 65535 }},
		{"max_hourly 为 0", func(cfg *Config) { cfg.MaxHourly = 0 }},
		{"ttl 为空", func(cfg *Config) { cfg.TTL = "" }},
		{"output 为 text", func(cfg *Config) { cfg.Output = "text" }},
		{"color 为 always", func(cfg *Config) { cfg.Color = "always" }},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			path := filepath.Join(privateDir(t), "config.json")
			cfg := Default()
			testCase.mutate(&cfg)
			if err := Save(path, cfg); err != nil {
				t.Fatalf("保存出错：%v", err)
			}
		})
	}
}

func TestSaveErrorMentionsPath(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	cfg := Default()
	cfg.Output = "xml"
	err := Save(path, cfg)
	if err == nil {
		t.Fatal("期望校验错误")
	}
	if strings.Contains(err.Error(), path) {
		t.Fatalf("值校验错误不应包含路径：%s", err.Error())
	}
}

func TestErrorUnwrap(t *testing.T) {
	cause := errors.New("底层错误")
	err := newError("CODE", "消息", cause)
	if !errors.Is(err, cause) {
		t.Fatal("Unwrap 未返回底层错误")
	}
	if err.Error() != "消息" {
		t.Fatalf("Error() = %q，期望 消息", err.Error())
	}
}
