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
	"runtime"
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
	if duration < 0 {
		return 0, fail("TTL_INVALID", "TTL 不能为负数。")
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
	creds := credentials{
		SecretID:  strings.TrimSpace(options.InitSecretID),
		SecretKey: strings.TrimSpace(options.InitSecretKey),
		Token:     strings.TrimSpace(options.InitToken),
	}
	if creds.Token == "" {
		creds.Token = strings.TrimSpace(os.Getenv("TENCENTCLOUD_SESSION_TOKEN"))
		if creds.Token == "" {
			creds.Token = strings.TrimSpace(os.Getenv("TENCENTCLOUD_TOKEN"))
		}
	}
	if creds.SecretID == "" || creds.SecretKey == "" {
		if options.InitNonInteract {
			return nil, fail("CREDENTIALS_MISSING", "非交互模式需要 --secret-id 和 --secret-key。")
		}
		output := command.Stderr
		if output == nil {
			output = os.Stderr
		}
		if term.IsTerminal(int(os.Stdin.Fd())) {
			_, _ = fmt.Fprintln(output, "配置腾讯云凭据\n在腾讯云 CAM 获取访问密钥。输入时隐藏字符，按回车继续。")
		}
		for index, field := range []struct {
			name  string
			value *string
		}{{"SecretId", &creds.SecretID}, {"SecretKey", &creds.SecretKey}} {
			if *field.value != "" {
				continue
			}
			value, err := readSecret(fmt.Sprintf("[%d/2] 腾讯云 %s: ", index+1, field.name), os.Stdin, output)
			if err != nil {
				return nil, fail("INIT_INPUT_FAILED", "无法读取 %s：%v", field.name, err)
			}
			*field.value = strings.TrimSpace(value)
			if *field.value == "" {
				return nil, fail("CREDENTIALS_MISSING", "请输入 %s。", field.name)
			}
		}
	}
	if !options.InitSkipVerify {
		command.progress("正在验证腾讯云凭据")
		client, err := cloud.NewTencentClient(cloudCredentials(creds))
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
		if ttl != defaultQuickstartTTL {
			result["next_command"] = "tct quickstart --ttl " + ttl + " --yes"
		}
		if command.Options.MaxHourly > 0 {
			result["next_command"] = fmt.Sprintf("%s --max-hourly %g", result["next_command"], command.Options.MaxHourly)
		}
		return result, nil
	}
	return command.runQuickstart(result, ttl)
}

func (command *commandContext) runQuickstart(result map[string]any, ttl string) (any, error) {
	command.progress("[1/4] 检查环境和凭据")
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
	command.progress("[2/4] 查询地域、库存和价格")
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
	command.progress("[3/4] 准备实例和本地代理，通常需要 1 到 3 分钟")
	upResult, upErr := command.upWithCandidates(candidates)
	if upErr != nil {
		markQuickstartStep(result, "up", "failed")
		result["next_command"] = "tct status"
		return result, preserveQuickstartDetails(upErr, result)
	}
	result["up"] = upResult
	markQuickstartStep(result, "up", "ok")
	command.progress("[4/4] 检查代理出口")
	checkResult, checkErr := command.check()
	if checkErr != nil {
		markQuickstartStep(result, "check", "failed")
		result["check"] = map[string]any{"error": checkErr.Error()}
		result["next_command"] = "tct check"
		return result, failDetails("QUICKSTART_FAILED", "快速开始流程在出口检查步骤失败。", result)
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
		} else if details, ok := appErr.Details.(map[string]any); ok {
			for key, value := range result {
				if _, exists := details[key]; !exists {
					details[key] = value
				}
			}
		} else {
			appErr.Details = map[string]any{"error_details": appErr.Details}
			for key, value := range result {
				appErr.Details.(map[string]any)[key] = value
			}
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
	} else if runtime.GOOS != "windows" {
		info, statErr := os.Stat(directory)
		if statErr != nil {
			return fail("CREDENTIAL_DIR_CREATE_FAILED", "无法读取凭据目录 %s：%v", directory, statErr)
		}
		if info.Mode().Perm()&0o077 != 0 {
			return fail(
				"CREDENTIAL_DIR_PERMISSIONS_FAILED",
				"凭据目录 %s 的权限是 %04o，组和其他用户可访问，请运行 chmod 700 %s 修正。",
				directory,
				info.Mode().Perm(),
				directory,
			)
		}
	}
	if !force {
		if _, err := os.Stat(path); err == nil {
			return fail("CREDENTIAL_FILE_EXISTS", "凭据文件已存在：%s。加 --force 覆盖。", path)
		}
	}
	return writePrivateJSON(path, storedCredentials{SecretID: creds.SecretID, SecretKey: creds.SecretKey, Token: creds.Token})
}

type listEntry struct {
	ID                    string            `json:"id"`
	Name                  string            `json:"name,omitempty"`
	Region                string            `json:"region"`
	Zone                  string            `json:"zone,omitempty"`
	State                 string            `json:"state"`
	IP                    string            `json:"ip,omitempty"`
	Source                string            `json:"source"`
	Orphan                bool              `json:"orphan"`
	InstanceType          string            `json:"instance_type,omitempty"`
	InstanceChargeType    string            `json:"instance_charge_type,omitempty"`
	ManagedBy             string            `json:"managed_by,omitempty"`
	RunID                 string            `json:"run_id,omitempty"`
	RestrictState         string            `json:"restrict_state,omitempty"`
	LatestOperation       string            `json:"latest_operation,omitempty"`
	LatestOperationState  string            `json:"latest_operation_state,omitempty"`
	DisableApiTermination bool              `json:"disable_api_termination,omitempty"`
	SecurityGroupIDs      []string          `json:"security_group_ids,omitempty"`
	IPv6Addresses         []string          `json:"ipv6_addresses,omitempty"`
	Tags                  map[string]string `json:"tags,omitempty"`
}

func (command *commandContext) list() (any, error) {
	state, err := loadMachineState(command.Paths.StateFile)
	if err != nil {
		return nil, err
	}
	entries := make([]listEntry, 0)
	localIndex := -1
	if state != nil && state.InstanceID != "" {
		entries = append(entries, listEntry{
			ID: state.InstanceID, Name: state.Name, Region: state.Region, Zone: state.Zone, State: state.CloudState,
			IP: state.IP, Source: "state", InstanceType: state.InstanceType,
		})
		localIndex = len(entries) - 1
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
				if localIndex >= 0 && state != nil && state.Region == region && state.InstanceID == instance.ID {
					merged := entries[localIndex]
					if merged.Name == "" {
						merged.Name = instance.Name
					}
					if instance.IP != "" {
						merged.IP = instance.IP
					}
					merged.State = instance.State
					merged.Zone = instance.Zone
					merged.InstanceType = instance.InstanceType
					merged.InstanceChargeType = instance.InstanceChargeType
					merged.ManagedBy = instance.ManagedBy
					merged.RunID = instance.RunID
					merged.RestrictState = instance.RestrictState
					merged.LatestOperation = instance.LatestOperation
					merged.LatestOperationState = instance.LatestOperationState
					merged.DisableApiTermination = instance.DisableApiTermination
					merged.SecurityGroupIDs = instance.SecurityGroupIds
					merged.IPv6Addresses = instance.IPv6Addresses
					merged.Tags = instance.Tags
					merged.Orphan = false
					entries[localIndex] = merged
					continue
				}
				entries = append(entries, listEntry{
					ID: instance.ID, Name: instance.Name, Region: region, Zone: instance.Zone,
					State: instance.State, IP: instance.IP, Source: "cloud", Orphan: true,
					InstanceType: instance.InstanceType, InstanceChargeType: instance.InstanceChargeType,
					ManagedBy: instance.ManagedBy, RunID: instance.RunID,
					RestrictState: instance.RestrictState, LatestOperation: instance.LatestOperation,
					LatestOperationState:  instance.LatestOperationState,
					DisableApiTermination: instance.DisableApiTermination,
					SecurityGroupIDs:      instance.SecurityGroupIds,
					IPv6Addresses:         instance.IPv6Addresses,
					Tags:                  instance.Tags,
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
	case reclaimedInstanceState(instance.State):
		result["already_gone"] = true
	case instance.ManagedBy != "tct":
		result["name"], result["tags"], result["managed_by"] = instance.Name, instance.Tags, instance.ManagedBy
		return nil, failDetails("INSTANCE_NOT_MANAGED", "目标实例没有 tct 托管标签，拒绝终止。", result)
	case instance.DisableApiTermination:
		result["name"], result["disable_api_termination"] = instance.Name, true
		result["terminated"] = false
		return result, failDetails("INSTANCE_PROTECTED", "实例开启了销毁保护，无法终止。", result)
	default:
		result["name"] = instance.Name
		if err := terminateInstanceWithRetry(ctx, command.Resource, region, instanceID); err != nil {
			result["terminate_error"] = err.Error()
			if errors.Is(err, cloud.ErrInstanceProtected) {
				result["terminated"] = false
				return result, failDetails("INSTANCE_PROTECTED", "实例开启了销毁保护，无法终止。", result)
			}
		}
		if err := command.Resource.WaitForTerminated(ctx, region, instanceID); err != nil {
			result["error"] = err.Error()
			if terminateErr, ok := result["terminate_error"].(string); ok && terminateErr != "" {
				result["error"] = terminateErr + "；" + err.Error()
			}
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
	var failures []error
	groupRecordSaved := false
	if state.SecurityGroup != "" && state.SecurityGroupOwned {
		if err := command.saveSecurityGroupRecord(state.Region, state.SecurityGroup); err != nil {
			failures = append(failures, err)
			result["security_group"] = map[string]any{
				"id":      state.SecurityGroup,
				"deleted": false,
				"error":   err.Error(),
			}
		} else {
			groupRecordSaved = true
			groupCtx, cancel := stdcontext.WithTimeout(stdcontext.Background(), 70*time.Second)
			groupErr := command.deleteOwnedGroup(groupCtx, state)
			cancel()
			result["security_group"] = map[string]any{
				"id":      state.SecurityGroup,
				"deleted": groupErr == nil,
			}
			if groupErr != nil {
				result["security_group"].(map[string]any)["error"] = groupErr.Error()
				failures = append(failures, failDetails(
					"SECURITY_GROUP_DELETE_FAILED",
					"实例已终止，但安全组删除失败，恢复记录已保留。",
					result,
				))
			}
		}
	}
	_, proxyErr := stopProxy(command.Paths.ProxyStatus)
	if proxyErr != nil {
		result["proxy_error"] = proxyErr.Error()
		failures = append(failures, proxyErr)
	} else {
		_ = removeIfExists(command.Paths.ProxyStatus)
		if groupRecordSaved || state.SecurityGroup == "" || !state.SecurityGroupOwned {
			_ = removeIfExists(command.Paths.StateFile)
		}
	}
	_ = clearWatchdog(command.Paths)
	var combined error
	for _, failure := range failures {
		combined = combineErrors(combined, failure)
	}
	return combined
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
	if active.State != "running" {
		details := map[string]any{
			"proxy": proxyViewOf(proxyStateWithDefaults(active, command.Options.ListenHost, command.Options.ListenPort)),
			"state": active.State,
		}
		if active.LastError != "" {
			details["error"] = active.LastError
		}
		return nil, failDetails("PROXY_NOT_RUNNING", "本地代理未运行，无法检查出口 IP。", details)
	}
	if active.ListenHost != "" {
		host = active.ListenHost
	}
	if active.ListenPort > 0 {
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
	return proxyCheckResult(response, address, target, started)
}

func proxyCheckResult(response *http.Response, address, target string, started time.Time) (any, error) {
	body, readErr := io.ReadAll(io.LimitReader(response.Body, 4097))
	exitIP := strings.TrimSpace(string(body))
	result := map[string]any{
		"proxy":       address,
		"url":         target,
		"status_code": response.StatusCode,
		"duration_ms": time.Since(started).Milliseconds(),
	}
	if readErr != nil {
		return nil, failDetails("PROXY_CHECK_FAILED", "读取出口 IP 失败："+readErr.Error(), result)
	}
	if response.StatusCode < 200 || response.StatusCode >= 300 || len(body) > 4096 || net.ParseIP(exitIP) == nil {
		message := fmt.Sprintf("出口 IP 待确认。HTTP 状态 %d，请核对检测地址。", response.StatusCode)
		failure := failDetails("PROXY_CHECK_FAILED", message, result)
		failure.Hint = "使用返回纯文本 IP 的地址运行 tct check --url URL。"
		return nil, failure
	}
	result["exit_ip"] = exitIP
	return result, nil
}
