package app

import (
	"errors"
	"io/fs"
	"os"
	"strings"
	"time"

	"github.com/hangone/TempCloudTunnel/internal/config"
)

func configError(err error) error {
	if err == nil {
		return nil
	}
	if typed, ok := err.(*config.Error); ok {
		return &Error{
			Code:     typed.Code,
			Message:  typed.Error(),
			Hint:     hintForCode(typed.Code),
			ExitCode: exitCodeForCode(typed.Code),
		}
	}
	return fail("CONFIG_ERROR", "配置操作失败：%v", err)
}

func (command *commandContext) config(args []string) (any, error) {
	if len(args) == 0 {
		return nil, fail("CONFIG_ACTION_REQUIRED", "tct config 需要 path、show、get、set 或 init。")
	}
	action := args[0]
	explicit := command.Options.ConfigPath
	save := func(cfg config.Config, result map[string]any) (any, error) {
		if err := config.Save(explicit, cfg); err != nil {
			return nil, configError(err)
		}
		result["path"], _ = config.Path(explicit)
		result["action"] = action
		return result, nil
	}
	switch action {
	case "init":
		if len(args) != 1 {
			return nil, fail("ARGUMENT_INVALID", "tct config init 不接受额外参数。")
		}
		path, err := config.Path(explicit)
		if err != nil {
			return nil, configError(err)
		}
		_, statErr := os.Stat(path)
		created := errors.Is(statErr, fs.ErrNotExist)
		if statErr != nil && !created {
			return nil, fail("CONFIG_FILE_STAT_FAILED", "无法读取配置文件 %s 的状态：%v", path, statErr)
		}
		cfg := config.Default()
		return save(cfg, map[string]any{"config": cfg, "created": created})
	case "path", "show":
		if len(args) != 1 {
			return nil, fail("ARGUMENT_INVALID", "tct config %s 不接受额外参数。", action)
		}
		path, err := config.Path(explicit)
		if err != nil {
			return nil, configError(err)
		}
		result := map[string]any{"action": action, "path": path}
		if action == "show" {
			cfg, err := config.Load(explicit)
			if err != nil {
				return nil, configError(err)
			}
			result["config"] = cfg
		}
		return result, nil
	case "get":
		if len(args) != 2 {
			return nil, fail("ARGUMENT_INVALID", "用法：tct config get KEY")
		}
	case "set":
		if len(args) != 3 {
			return nil, fail("ARGUMENT_INVALID", "用法：tct config set KEY VALUE")
		}
	default:
		return nil, fail("CONFIG_ACTION_UNKNOWN", "未知 config 操作：%s。", action)
	}
	cfg, err := config.Load(explicit)
	if err != nil {
		return nil, configError(err)
	}
	if action == "get" {
		value, err := config.Get(cfg, args[1])
		if err != nil {
			return nil, configError(err)
		}
		return map[string]any{"action": action, "key": args[1], "value": value}, nil
	}
	if err := config.Set(&cfg, args[1], args[2]); err != nil {
		return nil, configError(err)
	}
	return save(cfg, map[string]any{"key": args[1], "value": args[2], "saved": true})
}

func (command *commandContext) regionsCommand() (any, error) {
	ctx, cancel := command.withTimeout(time.Minute)
	defer cancel()
	regions, err := command.regions(ctx)
	if err != nil {
		return nil, err
	}
	return map[string]any{"regions": regions, "count": len(regions)}, nil
}

func (command *commandContext) stop() (any, error) {
	stopped, err := stopProxy(command.Paths.ProxyStatus)
	if err != nil {
		return nil, err
	}
	current, inspectErr := inspectProxy(command.Paths.ProxyStatus)
	if inspectErr != nil {
		return nil, inspectErr
	}
	return map[string]any{
		"stopped": stopped,
		"proxy":   proxyViewOf(current),
	}, nil
}

func (command *commandContext) restart() (any, error) {
	state, err := loadMachineState(command.Paths.StateFile)
	if err != nil {
		return nil, err
	}
	if state == nil {
		return nil, fail("STATE_MISSING", "没有实例状态，请先运行 tct up。")
	}
	if state.IP == "" {
		return nil, fail("INSTANCE_NO_PUBLIC_IP", "状态文件缺少实例公网 IP，请运行 tct status 检查。")
	}
	if stateExpired(state) {
		return nil, failDetails("STATE_EXPIRED", "实例已超过到期时间，请运行 tct down 清理后再创建。", map[string]any{
			"instance_id": state.InstanceID,
			"expires_at":  state.ExpiresAt,
		})
	}
	if !command.Options.ListenHostSet && state.ListenHost != "" {
		command.Options.ListenHost = state.ListenHost
	}
	if !command.Options.ListenPortSet && state.ListenPort > 0 {
		command.Options.ListenPort = state.ListenPort
	}
	if err := normalizeListenOptions("restart", &command.Options); err != nil {
		return nil, err
	}
	status, err := command.startProxy(state)
	if err != nil {
		return nil, err
	}
	state.ListenHost = command.Options.ListenHost
	state.ListenPort = status.ListenPort
	if err := saveMachineState(command.Paths.StateFile, state); err != nil {
		_, stopErr := stopProxy(command.Paths.ProxyStatus)
		return nil, combineErrors(err, stopErr)
	}
	result := map[string]any{
		"instance":  instanceViewOf(state),
		"proxy":     proxyViewOf(status),
		"socks_url": socksURL(command.Options.ListenHost, status.ListenPort),
	}
	if state.ExpiresAt != "" {
		if err := startWatchdog(command.Paths, state.ExpiresAt, command.Options.CredentialsPath); err != nil {
			result["watchdog_error"] = err.Error()
			result["watchdog"] = map[string]any{"enabled": false, "error": err.Error()}
		} else {
			result["watchdog"] = map[string]any{"enabled": true, "expires_at": state.ExpiresAt}
		}
	} else {
		result["watchdog"] = map[string]any{"enabled": false}
	}
	return result, nil
}

func (command *commandContext) env() (any, error) {
	active, err := inspectProxy(command.Paths.ProxyStatus)
	if err != nil {
		return nil, err
	}
	host := command.Options.ListenHost
	port := command.Options.ListenPort
	if active.State == "running" {
		host = active.ListenHost
		port = active.ListenPort
	}
	socks := socksURL(host, port)
	variables := make(map[string]string, 8)
	var script strings.Builder
	prefix, separator, quote := "export ", "=", shellQuote
	suffix := "unset SOCKS5_PROXY\n"
	switch strings.ToLower(command.Options.EnvShell) {
	case "", "sh", "bash", "zsh":
	case "fish":
		prefix, separator, suffix = "set -gx ", " ", "set -e SOCKS5_PROXY\n"
	case "powershell", "pwsh":
		prefix, separator, quote, suffix = "$env:", " = ", powershellQuote, "Remove-Item Env:SOCKS5_PROXY -ErrorAction SilentlyContinue\n"
	default:
		return nil, &Error{
			Code:     "ENV_SHELL_UNSUPPORTED",
			Message:  "不支持的 shell：" + command.Options.EnvShell + "。",
			Hint:     hintForCode("ENV_SHELL_UNSUPPORTED"),
			ExitCode: 2,
		}
	}
	emit := func(name, value string) {
		for _, key := range []string{name, strings.ToLower(name)} {
			variables[key] = value
			script.WriteString(prefix + key + separator + quote(value) + "\n")
		}
	}
	emit("ALL_PROXY", socks)
	emit("HTTP_PROXY", socks)
	emit("HTTPS_PROXY", socks)
	emit("NO_PROXY", "localhost,127.0.0.1,::1")
	script.WriteString(suffix)
	return map[string]any{
		"socks_url": socks,
		"shell":     command.Options.EnvShell,
		"variables": variables,
		"script":    script.String(),
	}, nil
}

func powershellQuote(value string) string {
	return "'" + strings.ReplaceAll(value, "'", "''") + "'"
}
