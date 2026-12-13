package app

import (
	"bytes"
	stdcontext "context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"math/big"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/hangone/TempCloudTunnel/internal/cloud"
	"github.com/hangone/TempCloudTunnel/internal/proxy"

	tcerr "github.com/tencentcloud/tencentcloud-sdk-go/tencentcloud/common/errors"
)

const (
	defaultListenHost = "127.0.0.1"
	defaultListenPort = 1080
	defaultInstance   = "TempCloudTunnel"
	defaultSSHPort    = 22
	maxProxyLogSize   = 4 * 1024 * 1024
)

// instanceUnconfirmed 识别云端未给出确定结论的情况，本地状态与安全组必须保留。
func instanceUnconfirmed(err error) bool {
	return errors.Is(err, cloud.ErrInstanceUnconfirmed)
}

type commandContext struct {
	Command         string
	Options         commandOptions
	Paths           paths
	Creds           credentials
	Scan            cloud.API
	Resource        cloud.ResourceAPI
	CredentialError string
	Context         stdcontext.Context
	Stdout          io.Writer
	Stderr          io.Writer
}

// baseContext 返回命令的根上下文。CLI 与 watchdog 使用 background，MCP 使用客户端请求上下文。
func (command *commandContext) baseContext() stdcontext.Context {
	if command.Context != nil {
		return command.Context
	}
	return stdcontext.Background()
}

// withTimeout 从命令根上下文派生超时，客户端取消时立即中止后续网络操作。
func (command *commandContext) withTimeout(timeout time.Duration) (stdcontext.Context, stdcontext.CancelFunc) {
	return stdcontext.WithTimeout(command.baseContext(), timeout)
}

func (command *commandContext) run() (any, error) {
	name := command.Command
	optional := name == "status" || name == "list" || name == "doctor" || name == "tui"
	if optional || commandNeedsCloud(name, command.Paths, command.Options) {
		creds, err := loadCredentials(command.Options.CredentialsPath)
		if err == nil {
			command.Creds = creds
			client, clientErr := cloud.NewTencentClient(cloud.Credentials(creds))
			if clientErr != nil {
				err = fail("CLOUD_CLIENT_FAILED", "无法创建腾讯云客户端：%v", clientErr)
			} else {
				command.Scan, command.Resource = client, client
			}
		}
		if err != nil {
			if !optional {
				return nil, err
			}
			command.CredentialError = err.Error()
		}
	}
	data, err := command.execute()
	if err == nil && command.CredentialError != "" && name != "tui" {
		if object, ok := data.(map[string]any); ok {
			object["credentials_error"] = command.CredentialError
		}
	}
	return data, err
}

func (command *commandContext) execute() (any, error) {
	needsLock := command.Command == "up" || command.Command == "down" || command.Command == "restart" ||
		command.Command == "stop" || command.Command == "reap" || command.Command == "terminate" ||
		(command.Command == "quickstart" && command.Options.QuickstartYes)
	if !needsLock {
		return command.executeUnlocked()
	}
	lock, err := command.lockState()
	if err != nil {
		return nil, err
	}
	defer lock.Close()
	return command.executeUnlocked()
}

func (command *commandContext) lockState() (*os.File, error) {
	lock, err := acquireStateLock(command.Paths.StateDir)
	if errors.Is(err, errStateLocked) {
		return nil, fail("STATE_BUSY", "状态目录正在被另一个 TempCloudTunnel 命令使用。")
	}
	if err != nil {
		return nil, fail("STATE_LOCK_FAILED", "无法锁定状态目录：%v", err)
	}
	return lock, nil
}

func (command *commandContext) executeUnlocked() (any, error) {
	switch command.Command {
	case "plan":
		return command.plan()
	case "up":
		return command.up()
	case "status":
		return command.status()
	case "down":
		return command.down()
	case "doctor":
		return command.doctor()
	case "logs":
		return command.logs()
	case "shell":
		return command.shell()
	case "exec":
		return command.exec(command.Options.RemoteCommand)
	case "init":
		return command.init()
	case "quickstart":
		return command.quickstart()
	case "tui":
		return command.tui()
	case "config":
		return command.config(command.Options.SubcommandArgs)
	case "regions":
		return command.regionsCommand()
	case "list":
		return command.list()
	case "terminate":
		return command.terminate()
	case "stop":
		return command.stop()
	case "restart":
		return command.restart()
	case "env":
		return command.env()
	case "check":
		return command.check()
	case "reap":
		return command.reap()
	case "commands":
		return commandCatalog(), nil
	default:
		return nil, fail("COMMAND_UNKNOWN", "未知命令：%s", command.Command)
	}
}

type commandOptions struct {
	ConfigPath       string
	StateDir         string
	CredentialsPath  string
	Text             bool
	OutputMode       string
	Output           string
	Region           string
	Zone             string
	InstanceType     string
	ImageID          string
	MaxHourly        float64
	SSHSource        string
	SecurityGroupID  string
	Name             string
	ListenHost       string
	ListenPort       int
	SSHUser          string
	SSHPort          int
	SSHBindAddress   string
	AcceptNewHostKey bool
	Lines            int
	Follow           bool
	RemoteCommand    string
	TTL              string
	Bandwidth        int
	WaitTimeout      time.Duration
	DryRun           bool
	NoProxy          bool
	Stream           bool
	ExecTimeout      time.Duration
	EnvShell         string
	SubcommandArgs   []string
	InstanceID       string
	Confirm          bool
	ReapDryRun       bool
	CheckURL         string
	CheckTimeout     time.Duration
	MCPPrintConfig   string
	SkillClient      string
	SkillProject     bool
	SkillDest        string
	SkillForce       bool
	SkillFlagsSet    bool
	QuickstartYes    bool
	QuickstartTTL    string
	InitSecretID     string
	InitSecretKey    string
	InitForce        bool
	InitSkipVerify   bool
	InitNonInteract  bool
	DoctorOffline    bool
	JSON             bool
}

func cloudInstanceName(label string) string {
	label = strings.TrimSpace(label)
	if strings.HasPrefix(label, defaultInstance+"-") || label == defaultInstance {
		return label
	}
	if label == "" {
		return defaultInstance
	}
	return defaultInstance + "-" + label
}

func validateInstanceName(name string) *Error {
	if len(name) > 64 {
		return fail(
			"INSTANCE_NAME_TOO_LONG",
			"腾讯云实例名称最长 64 个字符，当前为 %d 个字符。",
			len(name),
		)
	}
	return nil
}

type instanceView struct {
	ID            string  `json:"id"`
	Name          string  `json:"name"`
	Region        string  `json:"region"`
	Zone          string  `json:"zone"`
	IP            string  `json:"ip,omitempty"`
	User          string  `json:"user"`
	SSHPort       int     `json:"ssh_port"`
	TTL           string  `json:"ttl,omitempty"`
	ExpiresAt     string  `json:"expires_at,omitempty"`
	SecurityGroup string  `json:"security_group,omitempty"`
	InstanceType  string  `json:"instance_type"`
	ImageID       string  `json:"image_id"`
	Arch          string  `json:"arch,omitempty"`
	PriceHour     float64 `json:"price_hour,omitempty"`
	Created       string  `json:"created,omitempty"`
	CloudState    string  `json:"cloud_state,omitempty"`
}

type proxyView struct {
	State      string `json:"state"`
	PID        int    `json:"pid,omitempty"`
	PGID       int    `json:"pgid,omitempty"`
	RunID      string `json:"run_id,omitempty"`
	InstanceID string `json:"instance_id,omitempty"`
	ListenHost string `json:"listen_host"`
	ListenPort int    `json:"listen_port"`
	SSHHost    string `json:"ssh_host,omitempty"`
	SSHPort    int    `json:"ssh_port,omitempty"`
	StartedAt  string `json:"started_at,omitempty"`
	StoppedAt  string `json:"stopped_at,omitempty"`
	LastError  string `json:"last_error,omitempty"`
}

func (command *commandContext) regions(ctx stdcontext.Context) ([]string, error) {
	regions, err := command.Scan.Regions(ctx)
	if err != nil {
		return nil, fail("REGIONS_QUERY_FAILED", "无法查询腾讯云地域：%v", err)
	}
	if command.Options.Region == "" {
		return regions, nil
	}
	for _, region := range regions {
		if region == command.Options.Region {
			return []string{region}, nil
		}
	}
	return nil, failDetails(
		"REGION_UNAVAILABLE",
		fmt.Sprintf("账号无法访问地域 %s。", command.Options.Region),
		map[string]any{"region": command.Options.Region},
	)
}

func (command *commandContext) scanCandidates(ctx stdcontext.Context, requireComplete bool) ([]cloud.Candidate, []cloud.QueryError, error) {
	regions, err := command.regions(ctx)
	if err != nil {
		return nil, nil, err
	}
	scanOptions := cloud.ScanOptions{
		Zone:         command.Options.Zone,
		InstanceType: command.Options.InstanceType,
		ImageID:      command.Options.ImageID,
		MaxHourly:    command.Options.MaxHourly,
	}
	result, err := cloud.ScanAll(ctx, regions, func(scanCtx stdcontext.Context, region string) ([]cloud.Candidate, error) {
		items, scanErr := command.Scan.ScanRegion(scanCtx, region, scanOptions)
		return cloud.FilterCandidates(items, scanOptions.MaxHourly), scanErr
	})
	if err != nil {
		return nil, nil, fail("REGION_SCAN_FAILED", "扫描腾讯云地域失败：%v", err)
	}
	if queryErrors := scanQueryErrors(result.Errors); requireComplete && len(queryErrors) > 0 {
		return nil, queryErrors, failDetails(
			"REGION_SCAN_INCOMPLETE",
			"部分地域查询失败，无法确认最低价候选。",
			map[string]any{"query_errors": limitErrors(queryErrors)},
		)
	}
	if len(result.Candidates) == 0 {
		return nil, result.Errors, command.noCandidateError(result.Errors)
	}
	return result.Candidates, result.Errors, nil
}

func scanQueryErrors(errs []cloud.QueryError) []cloud.QueryError {
	filtered := make([]cloud.QueryError, 0, len(errs))
	for _, queryErr := range errs {
		if queryErr.Code != "IMAGE_INCOMPATIBLE" {
			filtered = append(filtered, queryErr)
		}
	}
	return filtered
}

func (command *commandContext) noCandidateError(queryErrors []cloud.QueryError) error {
	details := map[string]any{"query_errors": limitErrors(queryErrors)}
	for _, queryErr := range queryErrors {
		if queryErr.Code != "IMAGE_INCOMPATIBLE" {
			continue
		}
		details["image_id"] = command.Options.ImageID
		details["region"] = command.Options.Region
		return failDetails(
			"IMAGE_INCOMPATIBLE",
			fmt.Sprintf("镜像 %s 与当前地域和筛选条件下的可售机型均不兼容。", command.Options.ImageID),
			details,
		)
	}
	return failDetails(
		"NO_SELLABLE_CANDIDATE",
		"没有符合条件的可售抢占式实例。",
		details,
	)
}

func limitErrors(errs []cloud.QueryError) []cloud.QueryError {
	if len(errs) > 10 {
		return errs[:10]
	}
	return errs
}

func candidateView(candidate cloud.Candidate) map[string]any {
	return map[string]any{
		"region":        candidate.Region,
		"zone":          candidate.Zone,
		"instance_type": candidate.InstanceType,
		"cpu":           candidate.CPU,
		"memory_gb":     candidate.MemoryGB,
		"arch":          candidate.Arch,
		"image_id":      candidate.ImageID,
		"image_name":    candidate.ImageName,
		"hourly":        candidate.Hourly,
		"stock":         candidate.Stock,
	}
}

func (command *commandContext) plan() (any, error) {
	ctx, cancel := command.withTimeout(3 * time.Minute)
	defer cancel()
	candidates, queryErrors, err := command.scanCandidates(ctx, false)
	if err != nil {
		return nil, err
	}
	return planView(candidates, queryErrors), nil
}

func planView(candidates []cloud.Candidate, queryErrors []cloud.QueryError) map[string]any {
	public := make([]any, 0, 10)
	for _, candidate := range candidates[:min(10, len(candidates))] {
		public = append(public, candidateView(candidate))
	}
	return map[string]any{
		"recommended":       public[0],
		"candidates":        public,
		"count":             len(candidates),
		"query_errors":      limitErrors(queryErrors),
		"created_resources": false,
	}
}

func (command *commandContext) up() (any, error) {
	return command.upWithCandidates(nil)
}

func (command *commandContext) startProxy(instance *machineState) (proxyState, error) {
	return launchProxy(launchOptions{
		State: instance, Paths: command.Paths, Context: command.baseContext(),
		ListenHost: command.Options.ListenHost, ListenPort: command.Options.ListenPort,
		SSHUser: instance.User, SSHPort: instance.SSHPort,
		BindAddress: command.Options.SSHBindAddress, AcceptNewKey: command.Options.AcceptNewHostKey,
	})
}

func (command *commandContext) upWithCandidates(candidates []cloud.Candidate) (any, error) {
	ttl, err := parseTTL(command.Options.TTL)
	if err != nil {
		return nil, err
	}
	if command.Options.DryRun {
		return command.dryRunPlan()
	}
	instance, created, err := command.ensureInstance(command.waitTimeout(), candidates)
	if err != nil {
		return nil, err
	}
	if ttl > 0 {
		instance.TTL = ttl.String()
		instance.ExpiresAt = expiryTime(ttl)
	}
	if err := saveMachineState(command.Paths.StateFile, instance); err != nil {
		return nil, err
	}
	if command.Options.NoProxy {
		result := map[string]any{
			"active":   false,
			"reused":   !created,
			"instance": instanceViewOf(instance),
			"proxy":    proxyViewOf(proxyState{State: "stopped"}),
		}
		if instance.ExpiresAt != "" {
			result["expires_at"] = instance.ExpiresAt
		}
		command.recordWatchdog(result, instance.ExpiresAt)
		return result, nil
	}
	status, launchErr := command.startProxy(instance)
	if launchErr != nil {
		if created {
			if cleanupErr := command.cleanupInstance(stdcontext.Background(), instance); cleanupErr != nil {
				return nil, failDetails("PROXY_START_FAILED", "代理启动失败，实例清理也失败。", map[string]any{
					"proxy_error":   launchErr.Error(),
					"cleanup_error": cleanupErr.Error(),
					"instance_id":   instance.InstanceID,
				})
			}
		}
		return nil, launchErr
	}
	instance.ListenHost = command.Options.ListenHost
	instance.ListenPort = status.ListenPort
	if err := saveMachineState(command.Paths.StateFile, instance); err != nil {
		if created {
			if cleanupErr := command.cleanupInstance(stdcontext.Background(), instance); cleanupErr != nil {
				return nil, failDetails("STATE_WRITE_FAILED", "保存实例状态失败，实例清理也失败。", map[string]any{
					"state_error":   err.Error(),
					"cleanup_error": cleanupErr.Error(),
					"instance_id":   instance.InstanceID,
				})
			}
		}
		return nil, err
	}
	fingerprint, fingerprintErr := proxy.HostKeyFingerprint(command.Paths.KnownHosts, instance.IP, instance.SSHPort)
	result := map[string]any{
		"active":    true,
		"reused":    !created,
		"instance":  instanceViewOf(instance),
		"proxy":     proxyViewOf(status),
		"socks_url": socksURL(command.Options.ListenHost, status.ListenPort),
		"state_dir": command.Paths.StateDir,
	}
	if fingerprintErr == nil {
		result["host_key_fingerprint"] = fingerprint
	} else {
		result["host_key_fingerprint_error"] = fingerprintErr.Error()
	}
	if instance.ExpiresAt != "" {
		result["expires_at"] = instance.ExpiresAt
	}
	command.recordWatchdog(result, instance.ExpiresAt)
	return result, nil
}

// recordWatchdog 启动 watchdog 并写入结构化结果，同时保留 watchdog_error 兼容旧调用方。
func (command *commandContext) recordWatchdog(result map[string]any, expiresAt string) {
	if expiresAt == "" {
		result["watchdog"] = map[string]any{"enabled": false, "reason": "实例没有设置 TTL"}
		return
	}
	if err := startWatchdog(command.Paths, expiresAt, command.Options.CredentialsPath); err != nil {
		result["watchdog"] = map[string]any{"enabled": false, "error": err.Error(), "expires_at": expiresAt}
		result["watchdog_error"] = err.Error()
		return
	}
	result["watchdog"] = map[string]any{"enabled": true, "expires_at": expiresAt}
}

func (command *commandContext) waitTimeout() time.Duration {
	if command.Options.WaitTimeout > 0 {
		return command.Options.WaitTimeout
	}
	return 12 * time.Minute
}

func (command *commandContext) bandwidth() int {
	if command.Options.Bandwidth > 0 {
		return command.Options.Bandwidth
	}
	return 10
}

func (command *commandContext) dryRunPlan() (any, error) {
	ctx, cancel := command.withTimeout(3 * time.Minute)
	defer cancel()
	candidates, _, err := command.scanCandidates(ctx, true)
	if err != nil {
		return nil, err
	}
	instance := &machineState{
		Region:       candidates[0].Region,
		Zone:         candidates[0].Zone,
		InstanceType: candidates[0].InstanceType,
		ImageID:      candidates[0].ImageID,
		Arch:         candidates[0].Arch,
		PriceHour:    candidates[0].Hourly,
		User:         command.Options.SSHUser,
		SSHPort:      command.Options.SSHPort,
	}
	ttl, _ := parseTTL(command.Options.TTL)
	if ttl > 0 {
		instance.TTL = ttl.String()
		instance.ExpiresAt = expiryTime(ttl)
	}
	result := map[string]any{
		"dry_run":           true,
		"created_resources": false,
		"candidate":         candidateView(candidates[0]),
		"instance":          instanceViewOf(instance),
		"bandwidth_mbps":    command.Options.Bandwidth,
		"listen_host":       command.Options.ListenHost,
		"listen_port":       command.Options.ListenPort,
	}
	if instance.ExpiresAt != "" {
		result["expires_at"] = instance.ExpiresAt
	}
	return result, nil
}

func (command *commandContext) ensureInstance(timeout time.Duration, candidates []cloud.Candidate) (*machineState, bool, error) {
	ctx, cancel := command.withTimeout(timeout)
	defer cancel()
	if err := command.reconcilePendingRuns(ctx); err != nil {
		return nil, false, err
	}
	current, err := loadMachineState(command.Paths.StateFile)
	if err != nil {
		return nil, false, err
	}
	if stateExpired(current) {
		if _, downErr := command.down(); downErr != nil {
			return nil, false, downErr
		}
		current = nil
	}
	instance, reclaimed, err := command.reusable(ctx, current)
	if err != nil {
		return nil, false, err
	}
	created := instance == nil
	if created {
		if _, stopErr := stopProxy(command.Paths.ProxyStatus); stopErr != nil {
			return nil, false, stopErr
		}
		if reclaimed && current != nil {
			if current.SecurityGroupOwned && current.SecurityGroup != "" {
				if err := command.saveSecurityGroupRecord(current.Region, current.SecurityGroup); err != nil {
					return nil, false, err
				}
				if err := command.Resource.DeleteSecurityGroup(ctx, current.Region, current.SecurityGroup); err != nil {
					return nil, false, fail("SECURITY_GROUP_DELETE_FAILED", "实例已被回收，安全组删除失败：%v", err)
				}
				_ = removeIfExists(command.securityGroupRecordPath(current.Region))
			}
			_ = removeIfExists(command.Paths.StateFile)
		}
		if len(candidates) == 0 {
			candidates, _, err = command.scanCandidates(ctx, true)
			if err != nil {
				return nil, false, err
			}
		}
		instance, err = command.createInstance(ctx, candidates)
		if err != nil {
			return nil, false, err
		}
	}
	if err := command.removeOrphanSecurityGroups(instance.SecurityGroup); err != nil {
		if created {
			if cleanupErr := command.cleanupInstance(stdcontext.Background(), instance); cleanupErr != nil {
				return nil, false, failDetails("SECURITY_GROUP_DELETE_FAILED", "遗留安全组清理失败，新实例清理也失败。", map[string]any{
					"cleanup_error": cleanupErr.Error(),
					"instance_id":   instance.InstanceID,
				})
			}
		}
		return nil, false, err
	}
	return instance, created, nil
}

func (command *commandContext) ensureInstanceForRemote(timeout time.Duration) (*machineState, bool, error) {
	lock, err := command.lockState()
	if err != nil {
		return nil, false, err
	}
	instance, created, ensureErr := command.ensureInstance(timeout, nil)
	if closeErr := lock.Close(); closeErr != nil && ensureErr == nil {
		return nil, false, fail("STATE_LOCK_RELEASE_FAILED", "无法关闭状态目录锁文件：%v", closeErr)
	}
	return instance, created, ensureErr
}

func (command *commandContext) reconcilePendingRuns(ctx stdcontext.Context) error {
	records, err := loadPendingRuns(command.Paths.StateDir)
	if err != nil || len(records) == 0 {
		return err
	}
	if len(records) > 1 {
		identifiers := make([]string, 0, len(records))
		for _, record := range records {
			identifiers = append(identifiers, record.RunID)
		}
		return failDetails(
			"PENDING_RUNS_AMBIGUOUS",
			"待确认实例记录存在歧义，请先核对并清理云资源。",
			map[string]any{
				"run_ids":    identifiers,
				"state_file": fileExists(command.Paths.StateFile),
			},
		)
	}
	current, err := loadMachineState(command.Paths.StateFile)
	if err != nil {
		return err
	}
	record := records[0]
	var wait time.Duration
	if current == nil {
		wait = 10 * time.Second
		if err := command.removeOrphanSecurityGroups(record.SecurityGroup); err != nil {
			return err
		}
	}
	instanceID, found, queryErr := command.reconcilePendingRun(ctx, record, wait)
	if queryErr != nil {
		details := map[string]any{
			"run_id": record.RunID, "pending_file": pendingRunPath(command.Paths.StateDir, record.RunID),
			"security_group": record.SecurityGroup, "error": queryErr.Error(),
		}
		if current != nil {
			details["state_instance_id"] = current.InstanceID
		}
		return failDetails("PENDING_RUN_QUERY_FAILED", fmt.Sprintf("无法核对待确认实例记录 %s。", record.RunID), details)
	}
	if current != nil && (!found || current.Region != record.Region || current.InstanceID != instanceID) {
		return pendingConflict(record, current, instanceID, found)
	}
	if current == nil && found {
		if err := saveMachineState(command.Paths.StateFile, record.machine(instanceID)); err != nil {
			return err
		}
	}
	if !found && record.SecurityGroupOwned {
		if err := command.Resource.DeleteSecurityGroup(ctx, record.Region, record.SecurityGroup); err != nil {
			return failDetails("SECURITY_GROUP_DELETE_FAILED", "待确认实例不存在，安全组删除失败。", map[string]any{
				"run_id": record.RunID, "security_group": record.SecurityGroup, "error": err.Error(),
			})
		}
	}
	if found || record.SecurityGroupOwned {
		if err := removeIfExists(command.securityGroupRecordPath(record.Region)); err != nil {
			return fail("SECURITY_GROUP_RECORD_REMOVE_FAILED", "无法删除已接管实例的安全组记录：%v", err)
		}
	}
	if err := removePendingRun(command.Paths.StateDir, record.RunID); err != nil {
		return fail("PENDING_RUN_REMOVE_FAILED", "无法删除已核对的待确认记录：%v", err)
	}
	return nil
}

func (record pendingRun) machine(instanceID string) *machineState {
	return &machineState{
		InstanceID: instanceID, Name: record.InstanceName, Region: record.Region, Zone: record.Zone,
		User: record.SSHUser, SSHPort: record.SSHPort, Password: record.Password, SSHSource: record.SSHSource,
		SecurityGroup: record.SecurityGroup, SecurityGroupOwned: record.SecurityGroupOwned,
		InstanceType: record.InstanceType, ImageID: record.ImageID, Arch: record.Arch,
		PriceHour: record.Hourly, Created: record.CreatedAt,
	}
}

func pendingConflict(record pendingRun, current *machineState, instanceID string, found bool) error {
	details := map[string]any{
		"run_ids":           []string{record.RunID},
		"state_file":        true,
		"state_instance_id": current.InstanceID,
		"state_region":      current.Region,
		"security_group":    record.SecurityGroup,
	}
	if found {
		details["pending_instance_id"] = instanceID
		details["pending_region"] = record.Region
	} else {
		details["pending_instance_id"] = nil
		details["reason"] = "RunID 标签查询没有找到实例"
	}
	return failDetails(
		"PENDING_RUNS_AMBIGUOUS",
		"待确认实例记录与当前状态无法匹配，请先核对并清理云资源。",
		details,
	)
}

func (command *commandContext) reusable(ctx stdcontext.Context, current *machineState) (*machineState, bool, error) {
	if current == nil {
		return nil, false, nil
	}
	if current.InstanceID == "" || current.Region == "" {
		return nil, false, fail("STATE_INCOMPLETE", "状态文件缺少 instance_id 或 region。")
	}
	if current.User == "" {
		current.User = "ubuntu"
	}
	if current.SSHPort == 0 {
		current.SSHPort = defaultSSHPort
	}
	remote, err := command.Resource.DescribeInstance(ctx, current.Region, current.InstanceID)
	if errors.Is(err, cloud.ErrInstanceNotFound) {
		return nil, true, nil
	}
	if instanceUnconfirmed(err) || err == nil && remote == nil {
		return nil, false, failDetails(
			"INSTANCE_QUERY_UNCONFIRMED",
			"腾讯云没有返回实例状态，无法确认现有实例。",
			map[string]any{
				"instance_id": current.InstanceID,
				"region":      current.Region,
				"state_file":  true,
			},
		)
	}
	if err != nil {
		return nil, false, fail("INSTANCE_QUERY_FAILED", "无法查询实例 %s：%v", current.InstanceID, err)
	}
	if reclaimedInstanceState(remote.State) {
		return nil, true, nil
	}
	if remote.State != "RUNNING" {
		current.CloudState = remote.State
		return nil, false, failDetails(
			"INSTANCE_NOT_READY",
			fmt.Sprintf("现有实例 %s 当前状态为 %s，请稍后重试 up。", current.InstanceID, remote.State),
			map[string]any{"instance_id": current.InstanceID, "state": remote.State},
		)
	}
	if remote.IP != "" {
		current.IP = remote.IP
	}
	current.CloudState = remote.State
	if current.IP == "" {
		return nil, false, failDetails(
			"INSTANCE_NO_PUBLIC_IP",
			fmt.Sprintf("现有实例 %s 没有公网 IP。", current.InstanceID),
			map[string]any{"instance_id": current.InstanceID, "state": remote.State},
		)
	}
	return current, false, nil
}

func stateExpired(state *machineState) bool {
	if state == nil || state.ExpiresAt == "" {
		return false
	}
	expiresAt, err := time.Parse(time.RFC3339, state.ExpiresAt)
	if err != nil {
		return false
	}
	return !time.Now().Before(expiresAt)
}

func reclaimedInstanceState(state string) bool {
	switch state {
	case "TERMINATED", "LAUNCH_FAILED":
		return true
	}
	return false
}

func (command *commandContext) createInstance(ctx stdcontext.Context, candidates []cloud.Candidate) (*machineState, error) {
	sourceIP, err := resolveSourceIP(ctx, command.Options.SSHSource)
	if err != nil {
		return nil, err
	}
	groups := map[string]string{}
	var lastError error
	for _, candidate := range candidates[:min(15, len(candidates))] {
		groupID := command.Options.SecurityGroupID
		ownedGroup := groupID == ""
		if ownedGroup {
			groupID = groups[candidate.Region]
			if groupID == "" {
				groupName := fmt.Sprintf("tct-%d-%s", time.Now().Unix(), randomSuffix())
				groupID, err = command.Resource.CreateSecurityGroup(
					ctx,
					candidate.Region,
					sourceIP,
					groupName,
					command.Options.SSHPort,
				)
				if err != nil {
					lastError = err
					continue
				}
				groups[candidate.Region] = groupID
				if err := command.saveSecurityGroupRecord(candidate.Region, groupID); err != nil {
					command.cleanupGroups(stdcontext.Background(), groups)
					return nil, err
				}
			}
		}
		password, err := generatePassword()
		if err != nil {
			command.cleanupGroups(stdcontext.Background(), groups)
			return nil, err
		}
		token, err := newRunID()
		if err != nil {
			command.cleanupGroups(stdcontext.Background(), groups)
			return nil, err
		}
		pendingRecord := pendingRun{
			RunID:              token,
			ClientToken:        "tct-" + token,
			Region:             candidate.Region,
			Zone:               candidate.Zone,
			InstanceName:       cloudInstanceName(command.Options.Name),
			SSHUser:            command.Options.SSHUser,
			SSHPort:            command.Options.SSHPort,
			InstanceType:       candidate.InstanceType,
			ImageID:            candidate.ImageID,
			Arch:               candidate.Arch,
			Hourly:             candidate.Hourly,
			SecurityGroup:      groupID,
			SecurityGroupOwned: ownedGroup,
			SSHSource:          sourceIP,
			Password:           password,
		}
		if err := savePendingRun(command.Paths.StateDir, pendingRecord); err != nil {
			command.cleanupGroups(stdcontext.Background(), groups)
			return nil, err
		}
		instanceID, createErr := command.Resource.CreateInstance(ctx, candidate.Region, cloud.CreateRequest{
			Zone:              candidate.Zone,
			InstanceType:      candidate.InstanceType,
			ImageID:           candidate.ImageID,
			InstanceName:      pendingRecord.InstanceName,
			Password:          password,
			SecurityGroupID:   groupID,
			ClientToken:       pendingRecord.ClientToken,
			RunID:             token,
			InternetBandwidth: int64(command.bandwidth()),
			MaxHourly:         command.Options.MaxHourly,
		})
		if createErr != nil || instanceID == "" {
			if createErr == nil {
				createErr = errors.New("腾讯云创建实例后没有返回实例 ID")
			}
			uncertain := isUncertainCreateError(createErr)
			wait := 10 * time.Second
			if uncertain {
				wait = 30 * time.Second
			}
			recoveredID, recovered, recoverErr := command.reconcilePendingRun(ctx, pendingRecord, wait)
			if recoverErr != nil {
				return nil, command.createUncertainError(pendingRecord, createErr, recoverErr)
			}
			if !recovered {
				if uncertain {
					return nil, command.createUncertainError(pendingRecord, createErr, errors.New("RunID 标签查询没有找到实例"))
				}
				if err := removePendingRun(command.Paths.StateDir, token); err != nil {
					return nil, fail("PENDING_RUN_REMOVE_FAILED", "无法删除已核对的待确认记录：%v", err)
				}
				lastError = createErr
				continue
			}
			instanceID = recoveredID
		}
		state := pendingRecord.machine(instanceID)
		state.Name, state.Created = command.Options.Name, now()
		if err := command.saveCreatedInstance(state); err != nil {
			return nil, err
		}
		_ = removePendingRun(command.Paths.StateDir, token)
		_ = removeIfExists(command.securityGroupRecordPath(candidate.Region))
		delete(groups, candidate.Region)
		command.cleanupGroups(stdcontext.Background(), groups)
		remote, err := command.Resource.WaitForInstanceIP(ctx, candidate.Region, instanceID, func(cloudState string) {
			state.CloudState = cloudState
			_ = saveMachineState(command.Paths.StateFile, state)
		})
		if err != nil {
			cleanupErr := command.deleteInstanceAndGroup(stdcontext.Background(), state)
			if cleanupErr != nil {
				return nil, failDetails("INSTANCE_READY_FAILED", "实例创建后未能就绪，实例清理也失败。", map[string]any{
					"instance_id":   instanceID,
					"region":        candidate.Region,
					"error":         err.Error(),
					"cleanup_error": cleanupErr.Error(),
				})
			}
			return nil, failDetails("INSTANCE_READY_FAILED", "实例创建后未能就绪。", map[string]any{
				"instance_id": instanceID,
				"region":      candidate.Region,
				"error":       err.Error(),
			})
		}
		state.IP = remote.IP
		state.CloudState = remote.State
		if err := command.saveCreatedInstance(state); err != nil {
			return nil, err
		}
		return state, nil
	}
	command.cleanupGroups(stdcontext.Background(), groups)
	details := map[string]any{}
	if lastError != nil {
		details["last_error"] = lastError.Error()
	}
	return nil, failDetails("INSTANCE_CREATE_FAILED", "所有候选实例均创建失败。", details)
}

func (command *commandContext) saveCreatedInstance(state *machineState) error {
	err := saveMachineState(command.Paths.StateFile, state)
	if err == nil {
		return nil
	}
	if cleanupErr := command.deleteInstanceAndGroup(stdcontext.Background(), state); cleanupErr != nil {
		return failDetails("STATE_WRITE_FAILED", "保存实例状态失败，实例清理也失败。", map[string]any{
			"instance_id": state.InstanceID, "state_error": err.Error(), "cleanup_error": cleanupErr.Error(),
		})
	}
	return err
}

func (command *commandContext) cleanupGroups(ctx stdcontext.Context, groups map[string]string) {
	if command.Resource == nil || len(groups) == 0 {
		return
	}
	cleanupCtx, cancel := stdcontext.WithTimeout(ctx, 70*time.Second)
	defer cancel()
	for region, groupID := range groups {
		if err := command.Resource.DeleteSecurityGroup(cleanupCtx, region, groupID); err == nil {
			_ = removeIfExists(command.securityGroupRecordPath(region))
		}
	}
}

func isUncertainCreateError(err error) bool {
	if err == nil {
		return false
	}
	var sdkError *tcerr.TencentCloudSDKError
	if errors.As(err, &sdkError) {
		code := strings.ToLower(sdkError.Code)
		return code == "clienterror.networkerror" ||
			code == "clienterror.ioerror" ||
			code == "clienterror.httpstatuscodeerror" ||
			code == "clienterror.parsejsonerror"
	}
	return true
}

func (command *commandContext) reconcilePendingRun(
	ctx stdcontext.Context,
	record pendingRun,
	wait time.Duration,
) (string, bool, error) {
	deadline := time.Now().Add(wait)
	var lastErr error
	for {
		instances, err := command.Resource.FindInstancesByRunID(ctx, record.Region, record.RunID)
		switch {
		case err != nil:
			lastErr = err
		case len(instances) == 1:
			if instances[0].ID == "" {
				return "", false, cloud.ErrInstanceUnconfirmed
			}
			if instances[0].State != "TERMINATED" {
				return instances[0].ID, true, nil
			}
			return "", false, nil
		case len(instances) > 1:
			return "", false, fmt.Errorf("RunID %s 匹配到 %d 个实例", record.RunID, len(instances))
		}
		if wait == 0 || !time.Now().Add(time.Second).Before(deadline) {
			return "", false, lastErr
		}
		select {
		case <-ctx.Done():
			return "", false, ctx.Err()
		case <-time.After(time.Second):
		}
	}
}

func (command *commandContext) createUncertainError(record pendingRun, createErr, recoveryErr error) error {
	details := map[string]any{
		"region":         record.Region,
		"zone":           record.Zone,
		"instance_type":  record.InstanceType,
		"run_id":         record.RunID,
		"client_token":   record.ClientToken,
		"create_error":   createErr.Error(),
		"recovery_error": recoveryErr.Error(),
		"security_group": record.SecurityGroup,
		"pending_file":   pendingRunPath(command.Paths.StateDir, record.RunID),
	}
	if record.SecurityGroupOwned {
		if err := command.saveSecurityGroupRecord(record.Region, record.SecurityGroup); err != nil {
			details["record_error"] = err.Error()
		}
	}
	return failDetails(
		"INSTANCE_CREATE_UNCERTAIN",
		"实例创建结果无法确认，后续 up 或 down 会按 RunID 核对后再处理。",
		details,
	)
}

type securityGroupRecord struct {
	Region string `json:"region"`
	ID     string `json:"id"`
}

func (command *commandContext) securityGroupRecordPath(region string) string {
	return filepath.Join(command.Paths.StateDir, fmt.Sprintf("security-group-%s.json", region))
}

func (command *commandContext) saveSecurityGroupRecord(region, groupID string) error {
	return writePrivateJSON(command.securityGroupRecordPath(region), securityGroupRecord{
		Region: region,
		ID:     groupID,
	})
}

func (command *commandContext) removeOrphanSecurityGroups(protectedGroup string) error {
	if command.Resource == nil {
		return nil
	}
	matches, err := filepath.Glob(filepath.Join(command.Paths.StateDir, "security-group-*.json"))
	if err != nil {
		return fail("SECURITY_GROUP_STATE_INVALID", "无法检查安全组记录：%v", err)
	}
	for _, match := range matches {
		var record securityGroupRecord
		content, readErr := os.ReadFile(match)
		if readErr != nil {
			return fail("SECURITY_GROUP_STATE_INVALID", "无法读取安全组记录 %s：%v", match, readErr)
		}
		if err := json.Unmarshal(content, &record); err != nil || record.Region == "" || record.ID == "" {
			return fail("SECURITY_GROUP_STATE_INVALID", "安全组记录无效：%s", match)
		}
		if record.ID == protectedGroup {
			_ = removeIfExists(match)
			continue
		}
		cleanupCtx, cancel := stdcontext.WithTimeout(stdcontext.Background(), 30*time.Second)
		deleteErr := command.Resource.DeleteSecurityGroup(cleanupCtx, record.Region, record.ID)
		cancel()
		if deleteErr != nil {
			return fail("SECURITY_GROUP_DELETE_FAILED", "无法删除遗留安全组 %s：%v", record.ID, deleteErr)
		}
		_ = removeIfExists(match)
	}
	return nil
}

func (command *commandContext) deleteOwnedGroup(ctx stdcontext.Context, state *machineState) error {
	for attempt := 1; ; attempt++ {
		if err := ctx.Err(); err != nil {
			return err
		}
		err := command.Resource.DeleteSecurityGroup(ctx, state.Region, state.SecurityGroup)
		if err == nil {
			return removeIfExists(command.securityGroupRecordPath(state.Region))
		}
		if attempt == 20 {
			return err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(2 * time.Second):
		}
	}
}

func (command *commandContext) deleteInstanceAndGroup(ctx stdcontext.Context, state *machineState) error {
	cleanupCtx, cancel := stdcontext.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	var cleanupErrors []string
	terminateErr := command.Resource.TerminateInstance(cleanupCtx, state.Region, state.InstanceID)
	if terminateErr != nil {
		cleanupErrors = append(cleanupErrors, "终止实例："+terminateErr.Error())
	}
	waitErr := command.Resource.WaitForTerminated(cleanupCtx, state.Region, state.InstanceID)
	if waitErr != nil {
		cleanupErrors = append(cleanupErrors, "等待实例终止："+waitErr.Error())
	}
	if waitErr == nil && state.SecurityGroupOwned && state.SecurityGroup != "" {
		if err := command.deleteOwnedGroup(cleanupCtx, state); err != nil {
			cleanupErrors = append(cleanupErrors, fmt.Sprintf("删除安全组 %s：%v", state.SecurityGroup, err))
		}
	}
	if len(cleanupErrors) > 0 {
		_ = saveMachineState(command.Paths.StateFile, state)
		return fmt.Errorf("%s", strings.Join(cleanupErrors, "；"))
	}
	_ = removeIfExists(command.Paths.StateFile)
	return nil
}

func (command *commandContext) cleanupInstance(ctx stdcontext.Context, state *machineState) error {
	_, _ = stopProxy(command.Paths.ProxyStatus)
	return command.deleteInstanceAndGroup(ctx, state)
}

func (command *commandContext) status() (any, error) {
	state, err := loadMachineState(command.Paths.StateFile)
	if err != nil {
		return nil, err
	}
	proxyCurrent, proxyErr := inspectProxy(command.Paths.ProxyStatus)
	if proxyErr != nil {
		proxyCurrent = proxyState{State: "unknown"}
	}
	activeHost := proxyCurrent.ListenHost
	activePort := proxyCurrent.ListenPort
	if activeHost == "" {
		activeHost = command.Options.ListenHost
	}
	if activePort == 0 {
		activePort = command.Options.ListenPort
	}
	proxyView := proxyViewOf(proxyStateWithDefaults(proxyCurrent, command.Options.ListenHost, command.Options.ListenPort))
	if proxyErr != nil {
		proxyView.State = "unknown"
		proxyView.LastError = proxyErr.Error()
	}
	result := map[string]any{
		"active":    false,
		"instance":  nil,
		"proxy":     proxyView,
		"socks_url": socksURL(activeHost, activePort),
		"state_dir": command.Paths.StateDir,
		"watchdog":  watchdogStatus(command.Paths),
		"cloud": map[string]any{
			"present":   nil,
			"state":     nil,
			"reclaimed": false,
		},
	}
	if proxyErr != nil {
		result["proxy_error"] = proxyErr.Error()
	}
	if command.Resource == nil && command.CredentialError != "" {
		result["credentials_error"] = command.CredentialError
		result["cloud"] = map[string]any{
			"present":   nil,
			"state":     "UNKNOWN",
			"reclaimed": false,
			"error":     "没有可用的腾讯云凭据，未查询云端状态。",
		}
	}
	if state == nil {
		return result, nil
	}
	view := instanceViewOf(state)
	if state.ExpiresAt != "" {
		result["expires_at"] = state.ExpiresAt
		result["ttl"] = state.TTL
	}
	if state.InstanceID != "" && state.Region != "" && command.Resource != nil {
		ctx, cancel := command.withTimeout(45 * time.Second)
		defer cancel()
		remote, queryErr := command.Resource.DescribeInstance(ctx, state.Region, state.InstanceID)
		if errors.Is(queryErr, cloud.ErrInstanceNotFound) {
			result["cloud"] = map[string]any{"present": false, "state": "NOT_FOUND", "reclaimed": true}
			view.CloudState = "NOT_FOUND"
		} else if instanceUnconfirmed(queryErr) {
			result["cloud"] = map[string]any{
				"present": nil,
				"state":   "UNKNOWN",
				"error":   queryErr.Error(),
			}
		} else if queryErr != nil {
			result["cloud"] = map[string]any{
				"present": nil,
				"state":   nil,
				"error":   queryErr.Error(),
			}
		} else if remote == nil {
			result["cloud"] = map[string]any{
				"present": nil,
				"state":   "UNKNOWN",
				"error":   "腾讯云没有返回实例记录",
			}
		} else {
			view.CloudState = remote.State
			if remote.IP != "" {
				view.IP = remote.IP
			}
			result["cloud"] = map[string]any{"present": true, "state": remote.State, "reclaimed": false}
			result["active"] = remote.State == "RUNNING" &&
				proxyCurrent.State == "running" &&
				proxyCurrent.InstanceID == state.InstanceID
		}
	}
	result["instance"] = view
	return result, nil
}

func instanceViewOf(state *machineState) instanceView {
	if state == nil {
		return instanceView{}
	}
	return instanceView{
		ID:            state.InstanceID,
		Name:          state.Name,
		Region:        state.Region,
		Zone:          state.Zone,
		IP:            state.IP,
		User:          state.User,
		SSHPort:       state.SSHPort,
		TTL:           state.TTL,
		ExpiresAt:     state.ExpiresAt,
		SecurityGroup: state.SecurityGroup,
		InstanceType:  state.InstanceType,
		ImageID:       state.ImageID,
		Arch:          state.Arch,
		PriceHour:     state.PriceHour,
		Created:       state.Created,
		CloudState:    state.CloudState,
	}
}

func proxyViewOf(state proxyState) proxyView {
	return proxyView{
		State:      state.State,
		PID:        state.PID,
		PGID:       state.PGID,
		RunID:      state.RunID,
		InstanceID: state.InstanceID,
		ListenHost: defaultIfEmpty(state.ListenHost, defaultListenHost),
		ListenPort: state.ListenPort,
		SSHHost:    state.SSHHost,
		SSHPort:    state.SSHPort,
		StartedAt:  state.StartedAt,
		StoppedAt:  state.StoppedAt,
		LastError:  state.LastError,
	}
}

func proxyStateWithDefaults(state proxyState, host string, port int) proxyState {
	if state.ListenHost == "" {
		state.ListenHost = host
	}
	if state.ListenPort == 0 {
		state.ListenPort = port
	}
	return state
}

func socksURL(host string, port int) string {
	if port == 0 {
		port = defaultListenPort
	}
	if host == "" {
		host = defaultListenHost
	}
	if strings.Contains(host, ":") {
		host = "[" + host + "]"
	}
	return fmt.Sprintf("socks5h://%s:%d", host, port)
}

func (command *commandContext) down() (any, error) {
	ctx, cancel := command.withTimeout(4 * time.Minute)
	defer cancel()
	if err := command.reconcilePendingRunsForDown(ctx); err != nil {
		return nil, err
	}
	state, err := loadMachineState(command.Paths.StateFile)
	if err != nil {
		return nil, err
	}
	proxyStopped, proxyStopErr := stopProxy(command.Paths.ProxyStatus)
	if state == nil {
		var orphanErr error
		if command.Resource != nil {
			orphanErr = command.removeOrphanSecurityGroups("")
		}
		_ = clearWatchdog(command.Paths)
		if proxyStopErr != nil || orphanErr != nil {
			return nil, combineErrors(proxyStopErr, orphanErr)
		}
		return map[string]any{
			"stopped":        proxyStopped,
			"proxy":          proxyViewOf(proxyState{State: "stopped"}),
			"instance":       nil,
			"security_group": nil,
		}, nil
	}
	if state.InstanceID == "" || state.Region == "" {
		return nil, combineErrors(proxyStopErr, fail("STATE_INCOMPLETE", "状态文件缺少 instance_id 或 region。"))
	}
	if err := saveMachineState(command.Paths.StateFile, state); err != nil {
		return nil, combineErrors(proxyStopErr, err)
	}
	if state.SecurityGroup != "" && state.SecurityGroupOwned {
		if recordErr := command.saveSecurityGroupRecord(state.Region, state.SecurityGroup); recordErr != nil {
			return nil, combineErrors(proxyStopErr, recordErr)
		}
	}
	var cloudErrors []string
	remote, describeErr := command.Resource.DescribeInstance(ctx, state.Region, state.InstanceID)
	instanceNotFound := errors.Is(describeErr, cloud.ErrInstanceNotFound)
	unconfirmed := instanceUnconfirmed(describeErr)
	if describeErr != nil {
		cloudErrors = append(cloudErrors, "查询实例："+describeErr.Error())
	}
	if describeErr == nil && remote == nil {
		unconfirmed = true
		cloudErrors = append(cloudErrors, "查询实例：腾讯云没有返回实例记录，无法确认实例状态。")
	}
	terminated := instanceNotFound || (describeErr == nil && remote != nil && remote.State == "TERMINATED")
	if describeErr == nil && remote != nil && remote.State != "TERMINATED" {
		if err := command.Resource.TerminateInstance(ctx, state.Region, state.InstanceID); err != nil {
			cloudErrors = append(cloudErrors, "终止实例："+err.Error())
		} else if err := command.Resource.WaitForTerminated(ctx, state.Region, state.InstanceID); err != nil {
			cloudErrors = append(cloudErrors, "等待实例终止："+err.Error())
			if instanceUnconfirmed(err) {
				unconfirmed = true
			}
		} else {
			terminated = true
		}
	}
	if !terminated && !unconfirmed && describeErr == nil && remote != nil {
		unconfirmed = true
	}
	groupDeleted := false
	var groupError error
	if terminated && state.SecurityGroup != "" && state.SecurityGroupOwned {
		groupError = command.deleteOwnedGroup(ctx, state)
		groupDeleted = groupError == nil
	}
	cloudState := "UNKNOWN"
	status := "UNCONFIRMED"
	if instanceNotFound {
		cloudState = "NOT_FOUND"
	} else if remote != nil {
		cloudState = remote.State
	}
	if terminated {
		status = "TERMINATED"
	}
	result := map[string]any{
		"stopped": proxyStopped,
		"proxy":   proxyViewOf(proxyState{State: "stopped"}),
		"instance": map[string]any{
			"id":                  state.InstanceID,
			"region":              state.Region,
			"status":              status,
			"cloud_state":         cloudState,
			"terminated":          terminated,
			"state_retained":      !terminated,
			"present_before_down": remote != nil,
			"errors":              cloudErrors,
		},
		"security_group": map[string]any{
			"id":      state.SecurityGroup,
			"deleted": groupDeleted,
			"errors":  []string{},
		},
	}
	if groupError != nil {
		result["security_group"].(map[string]any)["errors"] = []string{groupError.Error()}
	}
	var orphanErr error
	if terminated && groupError == nil && command.Resource != nil {
		orphanErr = command.removeOrphanSecurityGroups(state.SecurityGroup)
	}
	if terminated && groupError == nil {
		if orphanErr != nil {
			result["security_group"].(map[string]any)["errors"] = []string{orphanErr.Error()}
			return result, failDetails(
				"SECURITY_GROUP_DELETE_FAILED",
				"实例已终止，但遗留安全组清理失败，恢复记录已保留。",
				result,
			)
		}
		removePaths := make([]string, 0, 2)
		if proxyStopErr == nil {
			removePaths = append(removePaths, command.Paths.StateFile, command.Paths.ProxyStatus)
		} else {
			result["proxy_stop_error"] = proxyStopErr.Error()
		}
		for _, path := range removePaths {
			if removeErr := removeIfExists(path); removeErr != nil {
				return result, failDetails("STATE_REMOVE_FAILED", "云资源已清理，但本地状态文件删除失败。", map[string]any{
					"path":  path,
					"error": removeErr.Error(),
				})
			}
		}
		_ = clearWatchdog(command.Paths)
	} else {
		_ = saveMachineState(command.Paths.StateFile, state)
	}
	var cloudError error
	if len(cloudErrors) > 0 {
		if unconfirmed {
			cloudError = failDetails("INSTANCE_QUERY_UNCONFIRMED", "查询结果不明确，云端资源清理未完成。", result)
		} else {
			cloudError = failDetails("INSTANCE_CLEANUP_FAILED", "云端资源清理未完成。", result)
		}
	}
	if groupError != nil {
		return result, combineErrors(
			combineErrors(combineErrors(proxyStopErr, cloudError), orphanErr),
			failDetails("SECURITY_GROUP_DELETE_FAILED", "实例已终止，但安全组删除失败。", result),
		)
	}
	return result, combineErrors(combineErrors(proxyStopErr, cloudError), orphanErr)
}

func (command *commandContext) reconcilePendingRunsForDown(ctx stdcontext.Context) error {
	return command.reconcilePendingRuns(ctx)
}

func combineErrors(first, second error) error {
	switch {
	case first == nil:
		return second
	case second == nil:
		return first
	}
	if appErr, ok := first.(*Error); ok {
		return failDetails(appErr.Code, first.Error()+"；"+second.Error(), appErr.Details)
	}
	return fmt.Errorf("%v；%v", first, second)
}

func (command *commandContext) doctor() (any, error) {
	checks := []map[string]any{
		{"name": "go", "ok": true, "value": runtime.Version()},
		{"name": "platform", "ok": true, "value": runtime.GOOS + "/" + runtime.GOARCH},
	}
	stateDirectory := command.Paths.StateDir
	ensureErr := ensureStateDir(stateDirectory)
	info, statErr := os.Stat(stateDirectory)
	stateOK := ensureErr == nil && statErr == nil && info != nil && info.IsDir() && (info.Mode().Perm()&0o077) == 0
	var stateError string
	if ensureErr != nil {
		stateError = ensureErr.Error()
	} else if statErr != nil {
		stateError = statErr.Error()
	} else if info == nil || !info.IsDir() {
		stateError = "状态路径不是目录"
	} else if probeErr := probeStateDirWritable(stateDirectory); probeErr != nil {
		stateOK = false
		stateError = "状态目录无法写入：" + probeErr.Error()
	}
	checks = append(checks, map[string]any{
		"name":  "state_dir",
		"ok":    stateOK,
		"value": command.Paths.StateDir,
	})
	if stateError != "" {
		checks[len(checks)-1]["error"] = stateError
	}
	credentials := credentialStatus(command.Options.CredentialsPath)
	credentialsOK := boolValue(credentials["configured"])
	credentialsErr := asString(credentials["error"])
	if credentialsErr != "" {
		credentialsOK = false
	}
	if !credentialsOK && credentialsErr == "" {
		credentialsErr = "未找到可用的腾讯云凭据"
	}
	checks = append(checks, map[string]any{
		"name":  "credentials",
		"ok":    credentialsOK,
		"value": credentials,
	})
	if credentialsErr != "" {
		checks[len(checks)-1]["error"] = credentialsErr
	}
	cloudClientOK := true
	var cloudClientError string
	if command.CredentialError != "" {
		cloudClientOK = false
		cloudClientError = command.CredentialError
	}
	cloudClientCheck := map[string]any{
		"name": "cloud_client",
		"ok":   cloudClientOK,
		"value": map[string]any{
			"initialized": command.Scan != nil,
		},
	}
	if cloudClientError != "" {
		cloudClientCheck["error"] = cloudClientError
	}
	checks = append(checks, cloudClientCheck)
	if credentialsOK && command.Scan != nil && !command.Options.DoctorOffline {
		ctx, cancel := command.withTimeout(15 * time.Second)
		regions, verifyErr := command.Scan.Regions(ctx)
		cancel()
		check := map[string]any{
			"name":  "credentials_online",
			"ok":    verifyErr == nil,
			"value": map[string]any{"regions": len(regions)},
		}
		if verifyErr != nil {
			check["error"] = verifyErr.Error()
			if !isCredentialFailure(verifyErr) {
				check["ok"] = true
				check["warning"] = verifyErr.Error()
			}
		}
		checks = append(checks, check)
	}
	proxyState, proxyErr := inspectProxy(command.Paths.ProxyStatus)
	checks = append(checks, map[string]any{
		"name":  "proxy_status",
		"ok":    proxyErr == nil,
		"value": proxyState,
	})
	if proxyErr != nil {
		checks[len(checks)-1]["error"] = proxyErr.Error()
	}
	busy := !portAvailable(command.Options.ListenHost, command.Options.ListenPort)
	ownedPort := proxyState.State == "running" &&
		proxyState.ListenHost == command.Options.ListenHost &&
		proxyState.ListenPort == command.Options.ListenPort
	checks = append(checks, map[string]any{
		"name": "default_port",
		"ok":   ownedPort || !busy,
		"value": map[string]any{
			"host": command.Options.ListenHost,
			"port": command.Options.ListenPort,
			"busy": busy,
		},
	})
	ready := true
	for _, check := range checks {
		if !boolValue(check["ok"]) {
			ready = false
			break
		}
	}
	result := map[string]any{
		"ready":     ready,
		"checks":    checks,
		"state_dir": command.Paths.StateDir,
	}
	if command.CredentialError != "" {
		result["credentials_error"] = command.CredentialError
	}
	return result, nil
}

func boolValue(value any) bool {
	converted, ok := value.(bool)
	return ok && converted
}

// probeStateDirWritable 在状态目录里真实创建并删除临时文件，确认后续命令能写入状态。
func probeStateDirWritable(directory string) error {
	handle, err := os.CreateTemp(directory, ".doctor-*")
	if err != nil {
		return err
	}
	name := handle.Name()
	_, writeErr := handle.Write([]byte("doctor\n"))
	closeErr := handle.Close()
	_ = os.Remove(name)
	if writeErr != nil {
		return writeErr
	}
	return closeErr
}

func isCredentialFailure(err error) bool {
	if err == nil {
		return false
	}
	text := strings.ToLower(err.Error())
	for _, marker := range []string{"authfailure", "secretidnotfound", "signaturefailure", "unauthorizedoperation"} {
		if strings.Contains(text, marker) {
			return true
		}
	}
	return false
}

func defaultIfEmpty(value, fallback string) string {
	if value == "" {
		return fallback
	}
	return value
}

func (command *commandContext) logs() (any, error) {
	path := command.Paths.ProxyLog
	text, _, err := logTail(path, command.Options.Lines, os.O_RDONLY)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		if logErr, ok := err.(*Error); ok {
			return nil, logErr
		}
		return nil, fail("LOG_READ_FAILED", "无法读取代理日志：%v", err)
	}
	return map[string]any{"path": path, "text": text, "following": false}, nil
}

func logTail(path string, lines, flags int) (string, os.FileInfo, error) {
	handle, err := os.OpenFile(path, flags, 0o600)
	if err != nil {
		return "", nil, err
	}
	defer handle.Close()
	info, err := handle.Stat()
	if err != nil {
		return "", nil, err
	}
	if info.Size() > maxProxyLogSize {
		return "", nil, fail("LOG_TOO_LARGE", "代理日志超过 4 MiB，请先手动轮转：%s", path)
	}
	if lines <= 0 {
		lines = 200
	}
	var block [16 << 10]byte
	buffer := block[:min(info.Size(), int64(len(block)))]
	for {
		start := info.Size() - int64(len(buffer))
		if _, err := handle.ReadAt(buffer, start); err != nil {
			return "", nil, err
		}
		text := bytes.TrimRight(buffer, "\n")
		index := len(text)
		for range lines {
			index = bytes.LastIndexByte(text[:index], '\n')
			if index < 0 {
				break
			}
		}
		if index >= 0 || start == 0 {
			return string(text[index+1:]), info, nil
		}
		buffer = make([]byte, min(info.Size(), int64(len(buffer))*2))
	}
}

func followLogs(path string, lines int, output io.Writer) error {
	text, previous, err := logTail(path, lines, os.O_CREATE|os.O_RDONLY)
	if err != nil {
		return err
	}
	if previous.Size() > 0 {
		if _, err := io.WriteString(output, text+"\n"); err != nil {
			return err
		}
	}
	for {
		time.Sleep(250 * time.Millisecond)
		previous, err = readAppendedLog(path, previous, output)
		if err != nil {
			return err
		}
	}
}

func readAppendedLog(path string, previous os.FileInfo, output io.Writer) (os.FileInfo, error) {
	handle, err := os.Open(path)
	if errors.Is(err, os.ErrNotExist) {
		return previous, nil
	}
	if err != nil {
		return nil, err
	}
	defer handle.Close()
	info, err := handle.Stat()
	if err != nil {
		return nil, err
	}
	offset := previous.Size()
	if !os.SameFile(previous, info) || info.Size() < offset {
		offset = 0
	}
	if size := info.Size() - offset; size > 0 {
		_, err = io.Copy(output, io.NewSectionReader(handle, offset, size))
	}
	return info, err
}

func generatePassword() (string, error) {
	lower := "abcdefghijklmnopqrstuvwxyz"
	upper := "ABCDEFGHIJKLMNOPQRSTUVWXYZ"
	digits := "0123456789"
	special := "!@#%^*-_"
	alphabet := lower + upper + digits + special
	required := []string{lower, upper, digits, special}
	password := make([]byte, 0, 18)
	for _, set := range required {
		index, err := randomIndex(len(set))
		if err != nil {
			return "", err
		}
		password = append(password, set[index])
	}
	for len(password) < 18 {
		index, err := randomIndex(len(alphabet))
		if err != nil {
			return "", err
		}
		password = append(password, alphabet[index])
	}
	for left := len(password) - 1; left > 0; left-- {
		right, err := randomIndex(left + 1)
		if err != nil {
			return "", err
		}
		password[left], password[right] = password[right], password[left]
	}
	return string(password), nil
}

func randomIndex(maximum int) (int, error) {
	if maximum <= 0 {
		return 0, fmt.Errorf("随机数范围必须大于零")
	}
	value, err := rand.Int(rand.Reader, big.NewInt(int64(maximum)))
	if err != nil {
		return 0, fail("RANDOM_FAILED", "无法生成随机数：%v", err)
	}
	return int(value.Int64()), nil
}

func randomSuffix() string {
	const alphabet = "abcdefghijklmnopqrstuvwxyz0123456789"
	bytes := make([]byte, 6)
	for index := range bytes {
		value, err := randomIndex(len(alphabet))
		if err != nil {
			return "fallback"
		}
		bytes[index] = alphabet[value]
	}
	return string(bytes)
}

func resolveSourceIP(ctx stdcontext.Context, source string) (string, error) {
	source = strings.TrimSpace(source)
	if source != "" && source != "auto" {
		ip, network, err := net.ParseCIDR(source)
		if err == nil {
			if ip.To4() == nil || network.IP.To4() == nil {
				return "", fail("SOURCE_IP_NOT_IPV4", "腾讯云安全组 SSH 来源需要 IPv4 地址或网段。")
			}
			return network.String(), nil
		}
		parsed := net.ParseIP(source)
		if parsed == nil || parsed.To4() == nil {
			return "", failDetails(
				"SOURCE_IP_INVALID",
				fmt.Sprintf("SSH 来源地址无效：%s", source),
				map[string]any{"source": source},
			)
		}
		return parsed.To4().String() + "/32", nil
	}
	services := []string{"https://api.ipify.org", "https://checkip.amazonaws.com", "https://ifconfig.me/ip"}
	client := &http.Client{Timeout: 6 * time.Second}
	for _, service := range services {
		if err := ctx.Err(); err != nil {
			return "", err
		}
		request, err := http.NewRequestWithContext(ctx, http.MethodGet, service, nil)
		if err != nil {
			continue
		}
		response, err := client.Do(request)
		if err != nil {
			continue
		}
		body, readErr := io.ReadAll(io.LimitReader(response.Body, 64))
		_ = response.Body.Close()
		if readErr != nil {
			continue
		}
		ip := net.ParseIP(strings.TrimSpace(string(body)))
		if ip != nil && ip.To4() != nil {
			return ip.To4().String() + "/32", nil
		}
	}
	return "", failDetails(
		"SOURCE_IP_UNRESOLVED",
		"无法确定本机公网 IPv4 地址。",
		map[string]any{"services": services},
	)
}

func normalizeListenOptions(command string, options *commandOptions) error {
	if options.ListenHost == "" {
		options.ListenHost = defaultListenHost
	}
	if options.ListenPort == 0 {
		options.ListenPort = defaultListenPort
	}
	if options.ListenPort < 1 || options.ListenPort > 65535 {
		return fail("LISTEN_PORT_INVALID", "--listen-port 必须在 1 到 65535 之间。")
	}
	if command == "plan" || command == "up" || command == "doctor" ||
		command == "restart" || command == "check" || command == "env" {
		if err := validateListenHost(options.ListenHost); err != nil {
			return fail("LISTEN_HOST_INVALID", "%v", err)
		}
	}
	if options.SSHPort == 0 {
		options.SSHPort = 22
	}
	if options.SSHPort < 1 || options.SSHPort > 65535 {
		return fail("SSH_PORT_INVALID", "--ssh-port 必须在 1 到 65535 之间。")
	}
	if options.SSHUser == "" {
		options.SSHUser = "ubuntu"
	}
	if options.ImageID != "" && options.Region == "" {
		return fail("IMAGE_ID_REQUIRES_REGION", "--image-id 需要同时提供 --region。")
	}
	if options.SecurityGroupID != "" && options.Region == "" {
		return fail("SECURITY_GROUP_REQUIRES_REGION", "--security-group-id 需要同时提供 --region。")
	}
	if options.Zone != "" && options.Region == "" {
		return fail("ZONE_REQUIRES_REGION", "--zone 需要同时提供 --region。")
	}
	if command == "up" && options.SSHPort != defaultSSHPort && options.ImageID == "" {
		return fail(
			"SSH_PORT_REQUIRES_CUSTOM_IMAGE",
			"官方 Ubuntu 镜像默认监听 22 端口，--ssh-port 仅适用于已配置 SSH 监听端口的 --image-id。",
		)
	}
	if math.IsNaN(options.MaxHourly) || math.IsInf(options.MaxHourly, 0) || options.MaxHourly < 0 {
		return fail("MAX_HOURLY_INVALID", "--max-hourly 必须大于零。")
	}
	if options.Bandwidth < 1 || options.Bandwidth > 200 {
		return fail("BANDWIDTH_INVALID", "--bandwidth 必须在 1 到 200 之间。")
	}
	if options.WaitTimeout <= 0 {
		return fail("DURATION_INVALID", "--wait-timeout 必须大于零。")
	}
	if options.Lines < 1 {
		return fail("LOG_LINES_INVALID", "--lines 必须大于零。")
	}
	return nil
}
