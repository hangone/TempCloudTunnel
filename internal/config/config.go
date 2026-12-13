package config

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"math"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"time"
)

const configVersion = 1

// Config 是 tct 的用户配置。字段标签与配置文件中的 JSON 键一一对应。
type Config struct {
	Version    int     `json:"version"`
	Region     string  `json:"region,omitempty"`
	MaxHourly  float64 `json:"max_hourly"`
	Name       string  `json:"name"`
	ListenHost string  `json:"listen_host"`
	ListenPort int     `json:"listen_port"`
	SSHUser    string  `json:"ssh_user"`
	SSHPort    int     `json:"ssh_port"`
	TTL        string  `json:"ttl,omitempty"`
	Bandwidth  int     `json:"bandwidth_mbps"`
	Output     string  `json:"output"`
	Color      string  `json:"color"`
}

// Default 返回出厂配置。Load 以它为底合并文件内容。
func Default() Config {
	return Config{
		Version:    configVersion,
		Name:       "TempCloudTunnel",
		ListenHost: "127.0.0.1",
		ListenPort: 1080,
		SSHUser:    "ubuntu",
		SSHPort:    22,
		Bandwidth:  10,
		Output:     "auto",
		Color:      "auto",
	}
}

// Load 读取配置文件。文件不存在时返回 Default 和 nil。
func Load(explicit string) (Config, error) {
	path, err := Path(explicit)
	if err != nil {
		return Default(), err
	}
	info, statErr := os.Stat(path)
	if statErr != nil {
		if errors.Is(statErr, fs.ErrNotExist) {
			return Default(), nil
		}
		return Default(), newError("CONFIG_FILE_STAT_FAILED", fmt.Sprintf("无法读取配置文件 %s 的状态：%v", path, statErr), statErr)
	}
	if !info.Mode().IsRegular() {
		return Default(), newError("CONFIG_FILE_NOT_REGULAR", fmt.Sprintf("配置文件 %s 是目录或特殊文件，请换成普通文件。", path), nil)
	}
	if runtime.GOOS != "windows" {
		if mode := info.Mode().Perm(); mode&0o077 != 0 {
			return Default(), newError("CONFIG_FILE_PERMISSIONS", fmt.Sprintf("配置文件 %s 的权限是 %04o，组和其他用户可访问，请运行 chmod 600 %s 修正。", path, mode, path), nil)
		}
	}
	data, readErr := os.ReadFile(path)
	if readErr != nil {
		return Default(), newError("CONFIG_FILE_READ_FAILED", fmt.Sprintf("无法读取配置文件 %s：%v", path, readErr), readErr)
	}
	cfg := Default()
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err = decoder.Decode(&cfg); err == nil {
		err = rejectTrailing(decoder)
	}
	if err != nil {
		return Default(), newError("CONFIG_JSON_INVALID", fmt.Sprintf("配置文件 %s 的 JSON 无效：%v", path, err), err)
	}
	if cfg.Version != configVersion {
		return Default(), newError("CONFIG_VERSION_UNSUPPORTED", fmt.Sprintf("配置文件 %s 的版本是 %d，当前只支持版本 %d。", path, cfg.Version, configVersion), nil)
	}
	if err := cfg.validate("", ""); err != nil {
		return Default(), newError(err.Code, fmt.Sprintf("配置文件 %s 的取值无效：%s", path, err.Message), err.Err)
	}
	return cfg, nil
}

func rejectTrailing(decoder *json.Decoder) error {
	var extra json.RawMessage
	if err := decoder.Decode(&extra); err == nil {
		return fmt.Errorf("文件在首个 JSON 对象之后还有内容")
	} else if !errors.Is(err, io.EOF) {
		return err
	}
	return nil
}

// Save 校验并原子写入配置文件。目录权限 0700，文件权限 0600。
func Save(explicit string, cfg Config) error {
	path, err := Path(explicit)
	if err != nil {
		return err
	}
	cfg.Version = configVersion
	if err := cfg.validate("", ""); err != nil {
		return err
	}
	data, marshalErr := json.MarshalIndent(cfg, "", "  ")
	if marshalErr != nil {
		return newError("CONFIG_ENCODE_FAILED", fmt.Sprintf("无法编码配置：%v", marshalErr), marshalErr)
	}
	data = append(data, '\n')

	directory := filepath.Dir(path)
	created, mkErr := mkdirPrivate(directory)
	if mkErr != nil {
		return newError("CONFIG_DIRECTORY_CREATE_FAILED", fmt.Sprintf("无法创建配置目录 %s：%v", directory, mkErr), mkErr)
	}
	if created {
		if chmodErr := os.Chmod(directory, 0o700); chmodErr != nil {
			return newError("CONFIG_DIRECTORY_PERMISSIONS_FAILED", fmt.Sprintf("无法设置配置目录权限 %s：%v", directory, chmodErr), chmodErr)
		}
	}
	temp, createErr := os.CreateTemp(directory, ".config-*.tmp")
	if createErr != nil {
		return newError("CONFIG_WRITE_FAILED", fmt.Sprintf("无法在 %s 创建临时文件：%v", directory, createErr), createErr)
	}
	tempPath := temp.Name()
	defer os.Remove(tempPath)

	if chmodErr := temp.Chmod(0o600); chmodErr != nil {
		temp.Close()
		return newError("CONFIG_WRITE_FAILED", fmt.Sprintf("无法设置临时文件权限 %s：%v", tempPath, chmodErr), chmodErr)
	}
	if _, writeErr := temp.Write(data); writeErr != nil {
		temp.Close()
		return newError("CONFIG_WRITE_FAILED", fmt.Sprintf("无法写入配置文件 %s：%v", path, writeErr), writeErr)
	}
	if syncErr := temp.Sync(); syncErr != nil {
		temp.Close()
		return newError("CONFIG_WRITE_FAILED", fmt.Sprintf("无法同步配置文件 %s：%v", path, syncErr), syncErr)
	}
	if closeErr := temp.Close(); closeErr != nil {
		return newError("CONFIG_WRITE_FAILED", fmt.Sprintf("无法关闭临时文件 %s：%v", tempPath, closeErr), closeErr)
	}
	if renameErr := os.Rename(tempPath, path); renameErr != nil {
		return newError("CONFIG_WRITE_FAILED", fmt.Sprintf("无法替换配置文件 %s：%v", path, renameErr), renameErr)
	}
	if dirErr := syncDirectory(directory); dirErr != nil {
		return newError("CONFIG_WRITE_FAILED", fmt.Sprintf("无法同步配置目录 %s：%v", directory, dirErr), dirErr)
	}
	return nil
}

func syncDirectory(directory string) error {
	handle, err := os.Open(directory)
	if err != nil {
		return err
	}
	syncErr := handle.Sync()
	closeErr := handle.Close()
	if syncErr != nil {
		return syncErr
	}
	return closeErr
}

func invalidValue(format string, args ...any) *Error {
	return newError("CONFIG_VALUE_INVALID", fmt.Sprintf(format, args...), nil)
}

func (cfg *Config) validate(key, input string) *Error {
	check := func(name string) bool { return key == "" || key == name }
	display := func(value string) string {
		if key != "" {
			return input
		}
		return value
	}
	if check("output") && cfg.Output != "auto" && cfg.Output != "json" && cfg.Output != "text" {
		return invalidValue("output 只能是 auto、json 或 text，当前值 %q。", display(cfg.Output))
	}
	if check("color") && cfg.Color != "auto" && cfg.Color != "always" && cfg.Color != "never" {
		return invalidValue("color 只能是 auto、always 或 never，当前值 %q。", display(cfg.Color))
	}
	for _, port := range []struct {
		name  string
		value int
	}{{"listen_port", cfg.ListenPort}, {"ssh_port", cfg.SSHPort}} {
		if check(port.name) && (port.value < 1 || port.value > 65535) {
			return invalidValue("%s 必须在 1 到 65535 之间，当前值 %d。", port.name, port.value)
		}
	}
	switch {
	case key == "listen_host" && cfg.ListenHost == "":
		return invalidValue("listen_host 不能为空，请填写监听地址，例如 %s。", Default().ListenHost)
	case check("listen_host") && cfg.ListenHost != "" && !net.ParseIP(cfg.ListenHost).IsLoopback():
		return invalidValue("listen_host 必须是回环地址，当前值 %q。", cfg.ListenHost)
	case key == "ssh_user" && cfg.SSHUser == "":
		return invalidValue("ssh_user 不能为空，请填写登录用户名，例如 %s。", Default().SSHUser)
	case check("max_hourly") && (math.IsNaN(cfg.MaxHourly) || math.IsInf(cfg.MaxHourly, 0)):
		if key != "" {
			return invalidValue("%s 必须是有限数值，当前值 %q。", key, input)
		}
		return invalidValue("max_hourly 必须是有限数值。")
	case check("max_hourly") && cfg.MaxHourly < 0:
		return invalidValue("max_hourly 不能是负数，当前值 %s。", formatFloat(cfg.MaxHourly))
	case check("bandwidth_mbps") && (cfg.Bandwidth < 0 || cfg.Bandwidth > 200):
		return invalidValue("bandwidth_mbps 只能是 0 或 1 到 200，当前值 %d。", cfg.Bandwidth)
	case check("ttl") && cfg.TTL != "":
		duration, err := time.ParseDuration(cfg.TTL)
		if err != nil {
			return newError("CONFIG_VALUE_INVALID", fmt.Sprintf("ttl %q 不是合法的时长，请使用 30m、2h 这类写法。", cfg.TTL), err)
		}
		if duration <= 0 {
			return invalidValue("ttl 必须大于 0，当前值 %q。", cfg.TTL)
		}
	}
	return nil
}

func mkdirPrivate(directory string) (bool, error) {
	info, err := os.Stat(directory)
	if err == nil {
		if !info.IsDir() {
			return false, fmt.Errorf("%s 不是目录", directory)
		}
		return false, nil
	}
	if !errors.Is(err, fs.ErrNotExist) {
		return false, err
	}
	if err := os.MkdirAll(directory, 0o700); err != nil {
		return false, err
	}
	return true, nil
}

func formatFloat(value float64) string {
	return strconv.FormatFloat(value, 'f', -1, 64)
}
