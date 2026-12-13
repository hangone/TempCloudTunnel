package app

import (
	stdcontext "context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/hangone/TempCloudTunnel/internal/cloud"
	"github.com/hangone/TempCloudTunnel/internal/config"
	"github.com/hangone/TempCloudTunnel/internal/proxy"

	"golang.org/x/term"
)

const defaultCheckURL = "https://api.ipify.org"
const defaultQuickstartTTL = "2h"

func parseTTL(value string) (time.Duration, error) {
	value = strings.TrimSpace(value)
	if value == "" {
		return 0, nil
	}
	duration, err := time.ParseDuration(value)
	if err != nil {
		return 0, fail("TTL_INVALID", "TTL 格式无效：%s。使用 30m、2h、8h 这类写法。", value)
	}
	if duration <= 0 {
		return 0, fail("TTL_INVALID", "TTL 必须大于零。")
	}
	return duration, nil
}

func expiryTime(ttl time.Duration) string {
	if ttl <= 0 {
		return ""
	}
	return time.Now().Add(ttl).UTC().Truncate(time.Second).Format(time.RFC3339)
}

func (command *commandContext) init() (any, error) {
	options := command.Options
	creds := credentials{SecretID: strings.TrimSpace(options.InitSecretID), SecretKey: strings.TrimSpace(options.InitSecretKey)}
	if creds.SecretID == "" || creds.SecretKey == "" {
		if options.InitNonInteract {
			return nil, fail("CREDENTIALS_MISSING", "非交互模式需要 --secret-id 和 --secret-key。")
		}
		output := command.Stderr
		if output == nil {
			output = os.Stderr
		}
		if term.IsTerminal(int(os.Stdin.Fd())) {
			_, _ = fmt.Fprintln(output, "先在腾讯云控制台创建子账号，并生成编程访问密钥。SecretKey 只显示一次。")
		}
		for _, field := range []struct {
			name  string
			value *string
		}{{"SecretId", &creds.SecretID}, {"SecretKey", &creds.SecretKey}} {
			if *field.value != "" {
				continue
			}
			value, err := readSecret("腾讯云 "+field.name+": ", os.Stdin, output)
			if err != nil {
				return nil, fail("INIT_INPUT_FAILED", "无法读取 %s：%v", field.name, err)
			}
			*field.value = strings.TrimSpace(value)
		}
	}
	if creds.SecretID == "" || creds.SecretKey == "" {
		return nil, fail("CREDENTIALS_MISSING", "SecretId 和 SecretKey 都必须提供。")
	}
	if !options.InitSkipVerify {
		client, err := cloud.NewTencentClient(cloud.Credentials(creds))
		if err != nil {
			return nil, fail("CLOUD_CLIENT_FAILED", "无法创建腾讯云客户端：%v", err)
		}
		ctx, cancel := command.withTimeout(30 * time.Second)
		_, verifyErr := client.Regions(ctx)
		cancel()
		if verifyErr != nil {
			return nil, fail("CREDENTIAL_VERIFY_FAILED", "凭据验证失败：%v", verifyErr)
		}
	}
	credentialPath, err := primaryCredentialPath(options.CredentialsPath)
	if err != nil {
		return nil, err
	}
	if writeErr := writeInitCredentials(credentialPath, creds, options.InitForce); writeErr != nil {
		return nil, writeErr
	}
	configPath, configErr := config.Path(options.ConfigPath)
	if configErr != nil {
		return nil, configError(configErr)
	}
	_, statErr := os.Stat(configPath)
	configCreated := errors.Is(statErr, fs.ErrNotExist) || statErr == nil && options.InitForce
	if configCreated {
		if saveErr := config.Save(options.ConfigPath, config.Default()); saveErr != nil {
			return nil, configError(saveErr)
		}
	} else if statErr != nil {
		return nil, fail("CONFIG_FILE_STAT_FAILED", "无法读取配置文件 %s 的状态：%v", configPath, statErr)
	}
	return map[string]any{
		"credentials_path": credentialPath,
		"config_path":      configPath,
		"config_created":   configCreated,
		"verified":         !options.InitSkipVerify,
	}, nil
}

// quickstart 把首次使用需要的配置、选型和创建步骤放在一个入口里。
// 默认只做检查并显示计划，确认后才创建计费资源。
func (command *commandContext) quickstart() (any, error) {
	ttl := strings.TrimSpace(command.Options.QuickstartTTL)
	if ttl == "" {
		ttl = defaultQuickstartTTL
	}
	parsedTTL, err := parseTTL(ttl)
	if err != nil {
		return nil, err
	}
	result := map[string]any{
		"ttl":     ttl,
		"apply":   command.Options.QuickstartYes,
		"dry_run": !command.Options.QuickstartYes,
		"estimate": map[string]any{
			"hourly_price_limit": command.Options.MaxHourly,
			"hours":              parsedTTL.Hours(),
			"traffic_extra":      true,
		},
		"steps": []any{
			map[string]any{"name": "credentials", "status": "pending", "command": "tct init"},
			map[string]any{"name": "doctor", "status": "pending", "command": "tct doctor"},
			map[string]any{"name": "plan", "status": "pending", "command": "tct plan"},
			map[string]any{"name": "up", "status": "pending", "command": "tct up --ttl " + ttl},
			map[string]any{"name": "check", "status": "pending", "command": "tct check"},
			map[string]any{"name": "down", "status": "pending", "command": "tct down"},
		},
	}
	if !command.Options.QuickstartYes {
		result["next_command"] = "tct quickstart --yes"
		return result, nil
	}
	return command.runQuickstart(result, ttl)
}

func (command *commandContext) runQuickstart(result map[string]any, ttl string) (any, error) {
	doctorResult, doctorErr := command.doctor()
	if doctorErr != nil {
		return result, doctorErr
	}
	doctorMap, _ := doctorResult.(map[string]any)
	if doctorMap == nil || !asBool(doctorMap["ready"]) {
		markQuickstartStep(result, "doctor", "failed")
		result["doctor"] = doctorMap
		result["next_command"] = "tct doctor"
		return result, failDetails(
			"QUICKSTART_NOT_READY",
			"环境检查没有通过，还没有创建实例。",
			result,
		)
	}
	markQuickstartStep(result, "credentials", "ok")
	markQuickstartStep(result, "doctor", "ok")
	result["doctor"] = doctorMap
	ctx, cancel := command.withTimeout(3 * time.Minute)
	candidates, queryErrors, planErr := command.scanCandidates(ctx, false)
	cancel()
	if planErr != nil {
		markQuickstartStep(result, "plan", "failed")
		result["next_command"] = "tct plan"
		return result, preserveQuickstartDetails(planErr, result)
	}
	result["plan"] = planView(candidates, queryErrors)
	markQuickstartStep(result, "plan", "ok")
	command.Options.TTL = ttl
	if len(queryErrors) > 0 {
		candidates = nil
	}
	upResult, upErr := command.upWithCandidates(candidates)
	if upErr != nil {
		markQuickstartStep(result, "up", "failed")
		result["next_command"] = "tct status"
		return result, preserveQuickstartDetails(upErr, result)
	}
	result["up"] = upResult
	markQuickstartStep(result, "up", "ok")
	checkResult, checkErr := command.check()
	if checkErr != nil {
		markQuickstartStep(result, "check", "failed")
		result["check"] = map[string]any{"error": checkErr.Error()}
		result["next_command"] = "tct check"
		return result, nil
	}
	result["check"] = checkResult
	markQuickstartStep(result, "check", "ok")
	result["next_command"] = "eval \"$(tct env)\""
	return result, nil
}

func preserveQuickstartDetails(err error, result map[string]any) error {
	if appErr, ok := err.(*Error); ok {
		if appErr.Details == nil {
			appErr.Details = result
		}
		return appErr
	}
	return failDetails("QUICKSTART_FAILED", err.Error(), result)
}

func markQuickstartStep(result map[string]any, name, status string) {
	steps, ok := result["steps"].([]any)
	if !ok {
		return
	}
	for _, entry := range steps {
		step, ok := entry.(map[string]any)
		if !ok || step["name"] != name {
			continue
		}
		step["status"] = status
	}
}

func readSecret(prompt string, input io.Reader, output io.Writer) (string, error) {
	if output == nil {
		output = os.Stderr
	}
	if input == nil {
		input = os.Stdin
	}
	_, _ = fmt.Fprint(output, prompt)
	if file, ok := input.(*os.File); ok && term.IsTerminal(int(file.Fd())) {
		value, err := term.ReadPassword(int(file.Fd()))
		_, _ = fmt.Fprintln(output)
		if err != nil {
			return "", err
		}
		return string(value), nil
	}
	var value string
	if _, err := fmt.Fscanln(input, &value); err != nil {
		return "", err
	}
	return value, nil
}

func writeInitCredentials(path string, creds credentials, force bool) error {
	directory := filepath.Dir(path)
	created, err := mkdirPrivate(directory)
	if err != nil {
		return fail("CREDENTIAL_DIR_CREATE_FAILED", "无法创建凭据目录 %s：%v", directory, err)
	}
	if created {
		if err := os.Chmod(directory, 0o700); err != nil {
			return fail("CREDENTIAL_DIR_PERMISSIONS_FAILED", "无法设置凭据目录权限：%v", err)
		}
	}
	if !force {
		if _, err := os.Stat(path); err == nil {
			return fail("CREDENTIAL_FILE_EXISTS", "凭据文件已存在：%s。加 --force 覆盖。", path)
		}
	}
	return writePrivateJSON(path, storedCredentials{SecretID: creds.SecretID, SecretKey: creds.SecretKey})
}

type listEntry struct {
	ID           string `json:"id"`
	Name         string `json:"name,omitempty"`
	Region       string `json:"region"`
	State        string `json:"state"`
	IP           string `json:"ip,omitempty"`
	Source       string `json:"source"`
	Orphan       bool   `json:"orphan"`
	InstanceType string `json:"instance_type,omitempty"`
}

func (command *commandContext) list() (any, error) {
	state, err := loadMachineState(command.Paths.StateFile)
	if err != nil {
		return nil, err
	}
	entries := make([]listEntry, 0)
	if state != nil && state.InstanceID != "" {
		entries = append(entries, listEntry{
			ID: state.InstanceID, Name: state.Name, Region: state.Region, State: state.CloudState,
			IP: state.IP, Source: "state", InstanceType: state.InstanceType,
		})
	}
	result := map[string]any{}
	if command.Resource != nil {
		ctx, cancel := command.withTimeout(90 * time.Second)
		defer cancel()
		regions := []string{command.Options.Region}
		if command.Options.Region == "" {
			regions, err = command.regions(ctx)
			if err != nil {
				result["cloud_error"] = err.Error()
			}
		}
		batches, failures := cloud.QueryRegions(ctx, regions, command.Resource.ListInstances)
		for index, region := range regions {
			if failures[index] != nil {
				if result["cloud_error"] == nil {
					result["cloud_error"] = fmt.Sprintf("查询地域 %s 的实例失败：%v", region, failures[index])
				}
				continue
			}
			for _, instance := range batches[index] {
				if state != nil && state.Region == region && state.InstanceID == instance.ID {
					continue
				}
				entries = append(entries, listEntry{
					ID: instance.ID, Name: instance.Name, Region: region, State: instance.State,
					IP: instance.IP, Source: "cloud", Orphan: true,
				})
			}
		}
		if ctx.Err() != nil && result["cloud_error"] == nil {
			result["cloud_error"] = ctx.Err().Error()
		}
	} else {
		if command.CredentialError != "" {
			result["credentials_error"] = command.CredentialError
		}
		if command.Creds.SecretID == "" || command.Creds.SecretKey == "" {
			result["cloud_error"] = "未配置腾讯云凭据，本次只列出本地状态"
		}
	}
	sort.Slice(entries, func(left, right int) bool {
		if entries[left].Region != entries[right].Region {
			return entries[left].Region < entries[right].Region
		}
		return entries[left].ID < entries[right].ID
	})
	result["instances"], result["count"] = entries, len(entries)
	return result, nil
}

func (command *commandContext) terminate() (any, error) {
	region, instanceID := command.Options.Region, command.Options.InstanceID
	if region == "" || instanceID == "" {
		return nil, fail("ARGUMENT_INVALID", "tct terminate 需要 --region 和 --instance-id。")
	}
	result := map[string]any{"region": region, "instance_id": instanceID}
	if !command.Options.Confirm {
		return nil, failDetails("CONFIRMATION_REQUIRED", "终止实例需要加 --yes。", result)
	}
	ctx, cancel := command.withTimeout(3 * time.Minute)
	defer cancel()
	local, err := loadMachineState(command.Paths.StateFile)
	if err != nil {
		return nil, err
	}
	localMatch := local != nil && local.InstanceID == instanceID && local.Region == region
	instance, err := command.Resource.DescribeInstance(ctx, region, instanceID)
	switch {
	case errors.Is(err, cloud.ErrInstanceNotFound):
		result["already_gone"] = true
	case instanceUnconfirmed(err) || err == nil && instance == nil:
		result["terminated"], result["already_gone"] = false, false
		result["cloud_state"], result["state_retained"] = "UNKNOWN", localMatch
		return result, failDetails("INSTANCE_QUERY_UNCONFIRMED", "腾讯云没有返回实例记录，无法确认实例状态。", result)
	case err != nil:
		return nil, fail("INSTANCE_QUERY_FAILED", "无法查询实例 %s：%v", instanceID, err)
	case instance.State == "TERMINATED":
		result["already_gone"] = true
	case instance.ManagedBy != "tct" && !localMatch:
		result["name"], result["tags"], result["managed_by"] = instance.Name, instance.Tags, instance.ManagedBy
		return nil, failDetails("INSTANCE_NOT_MANAGED", "目标实例没有 tct 托管标签，也没有对应的本地状态记录，拒绝终止。", result)
	default:
		result["name"] = instance.Name
		if err := command.Resource.TerminateInstance(ctx, region, instanceID); err != nil {
			return nil, fail("INSTANCE_TERMINATE_FAILED", "终止实例失败：%v", err)
		}
		if err := command.Resource.WaitForTerminated(ctx, region, instanceID); err != nil {
			result["error"] = err.Error()
			return nil, failDetails("INSTANCE_TERMINATE_UNCONFIRMED", "实例终止状态未确认。", result)
		}
	}
	result["terminated"] = true
	if localMatch {
		return result, command.releaseLocalState(ctx, local, result)
	}
	return result, nil
}

func (command *commandContext) releaseLocalState(
	ctx stdcontext.Context,
	state *machineState,
	result map[string]any,
) error {
	if state.SecurityGroup != "" && state.SecurityGroupOwned {
		if err := command.saveSecurityGroupRecord(state.Region, state.SecurityGroup); err != nil {
			return err
		}
		groupErr := command.deleteOwnedGroup(ctx, state)
		result["security_group"] = map[string]any{
			"id":      state.SecurityGroup,
			"deleted": groupErr == nil,
		}
		if groupErr != nil {
			result["security_group"].(map[string]any)["error"] = groupErr.Error()
			return failDetails("SECURITY_GROUP_DELETE_FAILED", "实例已终止，但安全组删除失败，恢复记录已保留。", result)
		}
	}
	_, proxyErr := stopProxy(command.Paths.ProxyStatus)
	if proxyErr != nil {
		result["proxy_error"] = proxyErr.Error()
	} else {
		_ = removeIfExists(command.Paths.ProxyStatus)
		_ = removeIfExists(command.Paths.StateFile)
	}
	_ = clearWatchdog(command.Paths)
	return proxyErr
}

func (command *commandContext) reap() (any, error) {
	state, err := loadMachineState(command.Paths.StateFile)
	if err != nil {
		return nil, err
	}
	result := map[string]any{
		"checked": 0,
		"reaped":  0,
		"skipped": 0,
		"dry_run": command.Options.ReapDryRun,
		"expired": false,
	}
	if state == nil {
		return result, nil
	}
	result["checked"] = 1
	if state.ExpiresAt == "" {
		result["skipped"] = 1
		result["reason"] = "实例没有设置到期时间"
		return result, nil
	}
	expiresAt, parseErr := time.Parse(time.RFC3339, state.ExpiresAt)
	if parseErr != nil {
		return nil, fail("STATE_INVALID", "状态文件中的 expires_at 无效：%s", state.ExpiresAt)
	}
	result["expires_at"] = state.ExpiresAt
	if time.Now().Before(expiresAt) {
		result["skipped"] = 1
		return result, nil
	}
	result["expired"] = true
	if command.Options.ReapDryRun {
		result["expired_items"] = []any{instanceViewOf(state)}
		result["instance"] = instanceViewOf(state)
		return result, nil
	}
	data, downErr := command.down()
	if downErr != nil {
		return nil, downErr
	}
	result["reaped"] = 1
	result["down"] = data
	return result, nil
}

func (command *commandContext) check() (any, error) {
	target := command.Options.CheckURL
	if target == "" {
		target = defaultCheckURL
	}
	timeout := command.Options.CheckTimeout
	if timeout <= 0 {
		timeout = 15 * time.Second
	}
	host := command.Options.ListenHost
	port := command.Options.ListenPort
	active, inspectErr := inspectProxy(command.Paths.ProxyStatus)
	if inspectErr != nil {
		return nil, inspectErr
	}
	if active.State == "running" {
		host = active.ListenHost
		port = active.ListenPort
	}
	if host == "" {
		host = defaultListenHost
	}
	if port == 0 {
		port = defaultListenPort
	}
	address := net.JoinHostPort(host, fmt.Sprintf("%d", port))
	dialer := proxy.SOCKS5Dialer{ProxyAddress: address, Timeout: timeout}
	client := &http.Client{
		Timeout: timeout,
		Transport: &http.Transport{
			DialContext: dialer.DialContext,
		},
	}
	started := time.Now()
	ctx, cancel := command.withTimeout(timeout)
	defer cancel()
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		return nil, fail("PROXY_CHECK_FAILED", "出口 IP 请求无效：%v", err)
	}
	response, err := client.Do(request)
	if err != nil {
		return nil, failDetails("PROXY_CHECK_FAILED", "通过代理请求失败："+err.Error(), map[string]any{
			"proxy": address,
			"url":   target,
		})
	}
	defer response.Body.Close()
	body := make([]byte, 4096)
	count, _ := response.Body.Read(body)
	exitIP := strings.TrimSpace(string(body[:count]))
	if parsed := net.ParseIP(exitIP); parsed == nil {
		exitIP = ""
	}
	return map[string]any{
		"proxy":       address,
		"url":         target,
		"status_code": response.StatusCode,
		"exit_ip":     exitIP,
		"duration_ms": time.Since(started).Milliseconds(),
	}, nil
}
