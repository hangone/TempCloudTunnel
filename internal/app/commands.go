package app

import (
	stdcontext "context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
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

type scanner interface {
	Regions(stdcontext.Context) ([]string, error)
	ScanRegion(stdcontext.Context, string, cloud.ScanOptions) ([]cloud.Candidate, error)
}

type resourceClient interface {
	cloud.ResourceAPI
}

type commandContext struct {
	Command  string
	Options  commandOptions
	Paths    paths
	Creds    credentials
	Scan     scanner
	Resource resourceClient
}

func (command *commandContext) execute() (any, error) {
	if command.Command != "up" && command.Command != "down" {
		return command.executeUnlocked()
	}
	lock, err := acquireStateLock(command.Paths.StateDir)
	if err != nil {
		if errors.Is(err, errStateLocked) {
			return nil, fail("STATE_BUSY", "状态目录正在被另一个 TempCloudTunnel 命令使用。")
		}
		return nil, fail("STATE_LOCK_FAILED", "无法锁定状态目录：%v", err)
	}
	defer lock.Close()
	return command.executeUnlocked()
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
	default:
		return nil, fail("COMMAND_UNKNOWN", "未知命令：%s", command.Command)
	}
}

type commandOptions struct {
	StateDir         string
	CredentialsPath  string
	Text             bool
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

func execute(command string, options commandOptions, scan scanner, resources resourceClient, creds credentials, filePaths paths) (any, error) {
	commandContext := &commandContext{
		Command:  command,
		Options:  options,
		Paths:    filePaths,
		Creds:    creds,
		Scan:     scan,
		Resource: resources,
	}
	return commandContext.execute()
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
	}
	result, err := cloud.ScanAll(ctx, regions, func(scanCtx stdcontext.Context, region string) ([]cloud.Candidate, error) {
		return command.Scan.ScanRegion(scanCtx, region, scanOptions)
	})
	if err != nil {
		return nil, nil, fail("REGION_SCAN_FAILED", "扫描腾讯云地域失败：%v", err)
	}
	result.Candidates = cloud.FilterCandidates(result.Candidates, command.Options.MaxHourly)
	queryErrors := scanQueryErrors(result.Errors)
	if requireComplete && len(queryErrors) > 0 {
		return nil, queryErrors, failDetails(
			"REGION_SCAN_INCOMPLETE",
			"部分地域查询失败，无法确认最低价候选。",
			map[string]any{"query_errors": limitErrors(queryErrors)},
		)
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
	ctx, cancel := stdcontext.WithTimeout(stdcontext.Background(), 3*time.Minute)
	defer cancel()
	candidates, queryErrors, err := command.scanCandidates(ctx, false)
	if err != nil {
		return nil, err
	}
	if len(candidates) == 0 {
		return nil, command.noCandidateError(queryErrors)
	}
	public := make([]any, 0, 10)
	for index, candidate := range candidates {
		if index == 10 {
			break
		}
		public = append(public, candidateView(candidate))
	}
	return map[string]any{
		"recommended":       candidateView(candidates[0]),
		"candidates":        public,
		"count":             len(candidates),
		"query_errors":      limitErrors(queryErrors),
		"created_resources": false,
	}, nil
}

func (command *commandContext) up() (any, error) {
	instance, created, err := command.ensureInstance(12 * time.Minute)
	if err != nil {
		return nil, err
	}
	status, launchErr := launchProxy(launchOptions{
		State:        instance,
		ListenHost:   command.Options.ListenHost,
		ListenPort:   command.Options.ListenPort,
		SSHUser:      instance.User,
		SSHPort:      instance.SSHPort,
		BindAddress:  command.Options.SSHBindAddress,
		AcceptNewKey: command.Options.AcceptNewHostKey,
		Paths:        command.Paths,
	})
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
	return result, nil
}

func (command *commandContext) ensureInstance(timeout time.Duration) (*machineState, bool, error) {
	ctx, cancel := stdcontext.WithTimeout(stdcontext.Background(), timeout)
	defer cancel()
	if err := command.reconcilePendingRuns(ctx); err != nil {
		return nil, false, err
	}
	current, err := loadMachineState(command.Paths.StateFile)
	if err != nil {
		return nil, false, err
	}
	instance, reclaimed, err := command.reusable(ctx, current)
	if err != nil {
		return nil, false, err
	}
	if instance != nil {
		if instance.User == "" {
			instance.User = "ubuntu"
		}
		if instance.SSHPort == 0 {
			instance.SSHPort = defaultSSHPort
		}
	}
	created := false
	if instance == nil {
		if current != nil && current.CloudState != "" {
			_ = removeIfExists(command.Paths.StateFile)
			current = nil
		}
		if _, stopErr := stopProxy(command.Paths.ProxyStatus); stopErr != nil {
			return nil, false, stopErr
		}
		if reclaimed && current != nil {
			if current.SecurityGroupOwned {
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
		candidates, queryErrors, scanErr := command.scanCandidates(ctx, true)
		if scanErr == nil && len(candidates) == 0 {
			scanErr = command.noCandidateError(queryErrors)
		}
		if scanErr != nil {
			return nil, false, scanErr
		}
		instance, err = command.createInstance(ctx, candidates)
		if err != nil {
			return nil, false, err
		}
		created = true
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
	lock, err := acquireStateLock(command.Paths.StateDir)
	if err != nil {
		if errors.Is(err, errStateLocked) {
			return nil, false, fail("STATE_BUSY", "状态目录正在被另一个 TempCloudTunnel 命令使用。")
		}
		return nil, false, fail("STATE_LOCK_FAILED", "无法锁定状态目录：%v", err)
	}
	instance, created, ensureErr := command.ensureInstance(timeout)
	if closeErr := lock.Close(); closeErr != nil && ensureErr == nil {
		return nil, false, fail("STATE_LOCK_RELEASE_FAILED", "无法关闭状态目录锁文件：%v", closeErr)
	}
	return instance, created, ensureErr
}

func (command *commandContext) reconcilePendingRuns(ctx stdcontext.Context) error {
	records, err := loadPendingRuns(command.Paths.StateDir)
	if err != nil {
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
	if len(records) == 1 && current != nil {
		return command.reconcilePendingAgainstState(ctx, records[0], current)
	}
	if len(records) == 1 && current == nil {
		if err := command.removeOrphanSecurityGroups(records[0].SecurityGroup); err != nil {
			return err
		}
	}
	for _, record := range records {
		instanceID, found, queryErr := command.reconcilePendingRun(ctx, record, 10*time.Second)
		if queryErr != nil {
			return failDetails(
				"PENDING_RUN_QUERY_FAILED",
				fmt.Sprintf("无法核对待确认实例记录 %s。", record.RunID),
				map[string]any{
					"run_id":         record.RunID,
					"pending_file":   pendingRunPath(command.Paths.StateDir, record.RunID),
					"security_group": record.SecurityGroup,
					"error":          queryErr.Error(),
				},
			)
		}
		if !found {
			if record.SecurityGroupOwned {
				if deleteErr := command.Resource.DeleteSecurityGroup(
					ctx,
					record.Region,
					record.SecurityGroup,
				); deleteErr != nil {
					return failDetails(
						"SECURITY_GROUP_DELETE_FAILED",
						"待确认实例不存在，安全组删除失败。",
						map[string]any{
							"run_id":         record.RunID,
							"security_group": record.SecurityGroup,
							"error":          deleteErr.Error(),
						},
					)
				}
				_ = removeIfExists(command.securityGroupRecordPath(record.Region))
			}
			if err := removePendingRun(command.Paths.StateDir, record.RunID); err != nil {
				return fail("PENDING_RUN_REMOVE_FAILED", "无法删除已失效的待确认记录：%v", err)
			}
			continue
		}
		state := &machineState{
			InstanceID:         instanceID,
			Name:               record.InstanceName,
			Region:             record.Region,
			Zone:               record.Zone,
			User:               record.SSHUser,
			SSHPort:            record.SSHPort,
			Password:           record.Password,
			SecurityGroup:      record.SecurityGroup,
			SecurityGroupOwned: record.SecurityGroupOwned,
			InstanceType:       record.InstanceType,
			ImageID:            record.ImageID,
			Arch:               record.Arch,
			PriceHour:          record.Hourly,
			Created:            record.CreatedAt,
			SSHSource:          record.SSHSource,
		}
		if err := saveMachineState(command.Paths.StateFile, state); err != nil {
			return err
		}
		if err := removeIfExists(command.securityGroupRecordPath(record.Region)); err != nil {
			return fail("SECURITY_GROUP_RECORD_REMOVE_FAILED", "无法删除已接管实例的安全组记录：%v", err)
		}
		if err := removePendingRun(command.Paths.StateDir, record.RunID); err != nil {
			return fail("PENDING_RUN_REMOVE_FAILED", "无法删除已核对的待确认记录：%v", err)
		}
	}
	return nil
}

func (command *commandContext) reconcilePendingAgainstState(
	ctx stdcontext.Context,
	record pendingRun,
	current *machineState,
) error {
	instanceID, found, queryErr := command.reconcilePendingRun(ctx, record, 0)
	if queryErr != nil {
		return failDetails(
			"PENDING_RUN_QUERY_FAILED",
			fmt.Sprintf("无法核对待确认实例记录 %s。", record.RunID),
			map[string]any{
				"run_id":            record.RunID,
				"pending_file":      pendingRunPath(command.Paths.StateDir, record.RunID),
				"state_instance_id": current.InstanceID,
				"security_group":    record.SecurityGroup,
				"error":             queryErr.Error(),
			},
		)
	}
	if found && record.Region == current.Region && instanceID == current.InstanceID {
		if err := removeIfExists(command.securityGroupRecordPath(record.Region)); err != nil {
			return fail("SECURITY_GROUP_RECORD_REMOVE_FAILED", "无法删除已接管实例的安全组记录：%v", err)
		}
		if err := removePendingRun(command.Paths.StateDir, record.RunID); err != nil {
			return fail("PENDING_RUN_REMOVE_FAILED", "无法删除已核对的待确认记录：%v", err)
		}
		return nil
	}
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
	if err != nil {
		return nil, false, fail("INSTANCE_QUERY_FAILED", "无法查询实例 %s：%v", current.InstanceID, err)
	}
	if remote == nil || reclaimedInstanceState(remote.State) {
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
	for index, candidate := range candidates {
		if index == 15 {
			break
		}
		groupID := command.Options.SecurityGroupID
		ownedGroup := false
		if groupID == "" {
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
					_ = command.Resource.DeleteSecurityGroup(stdcontext.Background(), candidate.Region, groupID)
					command.cleanupGroups(stdcontext.Background(), groups)
					return nil, err
				}
			}
			ownedGroup = true
		} else {
			ownedGroup = false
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
			InternetBandwidth: 10,
			MaxHourly:         command.Options.MaxHourly,
		})
		if createErr != nil {
			if !isUncertainCreateError(createErr) {
				recoveredID, recovered, recoverErr := command.reconcilePendingRun(ctx, pendingRecord, 10*time.Second)
				if recoverErr != nil {
					return nil, command.createUncertainError(pendingRecord, createErr, recoverErr)
				}
				if recovered {
					instanceID = recoveredID
				} else {
					_ = removePendingRun(command.Paths.StateDir, token)
					lastError = createErr
					continue
				}
			} else {
				recoveredID, recovered, recoverErr := command.reconcilePendingRun(ctx, pendingRecord, 30*time.Second)
				if recoverErr != nil {
					return nil, command.createUncertainError(pendingRecord, createErr, recoverErr)
				}
				if !recovered || recoveredID == "" {
					return nil, command.createUncertainError(
						pendingRecord,
						createErr,
						fmt.Errorf("RunID 标签查询没有找到实例"),
					)
				}
				instanceID = recoveredID
			}
		}
		if instanceID == "" {
			recoveredID, recovered, recoverErr := command.reconcilePendingRun(ctx, pendingRecord, 30*time.Second)
			if recoverErr != nil {
				return nil, command.createUncertainError(
					pendingRecord,
					fmt.Errorf("腾讯云创建实例后没有返回实例 ID"),
					recoverErr,
				)
			}
			if !recovered || recoveredID == "" {
				return nil, command.createUncertainError(
					pendingRecord,
					fmt.Errorf("腾讯云创建实例后没有返回实例 ID"),
					fmt.Errorf("RunID 标签查询没有找到实例"),
				)
			}
			instanceID = recoveredID
		}
		state := &machineState{
			InstanceID:         instanceID,
			Name:               command.Options.Name,
			Region:             candidate.Region,
			Zone:               candidate.Zone,
			User:               command.Options.SSHUser,
			SSHPort:            command.Options.SSHPort,
			Password:           password,
			SecurityGroup:      groupID,
			SecurityGroupOwned: ownedGroup,
			InstanceType:       candidate.InstanceType,
			ImageID:            candidate.ImageID,
			Arch:               candidate.Arch,
			PriceHour:          candidate.Hourly,
			Created:            now(),
			SSHSource:          sourceIP,
		}
		if err := saveMachineState(command.Paths.StateFile, state); err != nil {
			if cleanupErr := command.deleteInstanceAndGroup(stdcontext.Background(), state); cleanupErr != nil {
				return nil, failDetails("STATE_WRITE_FAILED", "保存实例状态失败，实例清理也失败。", map[string]any{
					"instance_id":   instanceID,
					"state_error":   err.Error(),
					"cleanup_error": cleanupErr.Error(),
				})
			}
			return nil, err
		}
		_ = removePendingRun(command.Paths.StateDir, token)
		_ = removeIfExists(command.securityGroupRecordPath(candidate.Region))
		command.cleanupGroupsExcept(stdcontext.Background(), groups, candidate.Region)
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
		if err := saveMachineState(command.Paths.StateFile, state); err != nil {
			if cleanupErr := command.deleteInstanceAndGroup(stdcontext.Background(), state); cleanupErr != nil {
				return nil, failDetails("STATE_WRITE_FAILED", "保存实例状态失败，实例清理也失败。", map[string]any{
					"instance_id":   instanceID,
					"state_error":   err.Error(),
					"cleanup_error": cleanupErr.Error(),
				})
			}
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

func (command *commandContext) cleanupGroups(ctx stdcontext.Context, groups map[string]string) {
	if command.Resource == nil {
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

func (command *commandContext) cleanupGroupsExcept(
	ctx stdcontext.Context,
	groups map[string]string,
	keepRegion string,
) {
	if command.Resource == nil {
		return
	}
	cleanupCtx, cancel := stdcontext.WithTimeout(ctx, 70*time.Second)
	defer cancel()
	for region, groupID := range groups {
		if region == keepRegion {
			continue
		}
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
			if instances[0].State != "TERMINATED" {
				return instances[0].ID, true, nil
			}
			return "", false, nil
		case len(instances) > 1:
			return "", false, fmt.Errorf("RunID %s 匹配到 %d 个实例", record.RunID, len(instances))
		case wait == 0:
			return "", false, nil
		}
		if wait == 0 || !time.Now().Add(time.Second).Before(deadline) {
			if lastErr != nil {
				return "", false, lastErr
			}
			return "", false, nil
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
	if err := command.saveSecurityGroupRecord(record.Region, record.SecurityGroup); err != nil {
		details["record_error"] = err.Error()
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
	terminated := waitErr == nil
	if terminated && state.SecurityGroupOwned {
		deleted := false
		var lastDeleteErr error
		cleanupDone := false
		for attempt := 0; attempt < 20; attempt++ {
			if err := command.Resource.DeleteSecurityGroup(cleanupCtx, state.Region, state.SecurityGroup); err == nil {
				_ = removeIfExists(command.securityGroupRecordPath(state.Region))
				deleted = true
				break
			} else {
				lastDeleteErr = err
			}
			select {
			case <-cleanupCtx.Done():
				cleanupErrors = append(cleanupErrors, fmt.Sprintf("删除安全组 %s：%v", state.SecurityGroup, cleanupCtx.Err()))
				cleanupDone = true
			case <-time.After(2 * time.Second):
			}
			if cleanupDone {
				break
			}
		}
		if !deleted && lastDeleteErr != nil {
			message := "删除安全组 " + state.SecurityGroup
			message += "：" + lastDeleteErr.Error()
			cleanupErrors = append(cleanupErrors, message)
		}
	}
	if len(cleanupErrors) > 0 {
		_ = saveMachineState(command.Paths.StateFile, state)
		return fmt.Errorf("%s", strings.Join(cleanupErrors, "；"))
	}
	if !terminated {
		_ = saveMachineState(command.Paths.StateFile, state)
		return fmt.Errorf("实例 %s 的终止状态尚未确认", state.InstanceID)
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
	proxyState, err := inspectProxy(command.Paths.ProxyStatus)
	if err != nil {
		return nil, err
	}
	activeHost := proxyState.ListenHost
	activePort := proxyState.ListenPort
	if activeHost == "" {
		activeHost = command.Options.ListenHost
	}
	result := map[string]any{
		"active":    false,
		"instance":  nil,
		"proxy":     proxyViewOf(proxyState),
		"socks_url": socksURL(activeHost, activePort),
		"state_dir": command.Paths.StateDir,
		"cloud": map[string]any{
			"present":   nil,
			"state":     nil,
			"reclaimed": false,
		},
	}
	if state == nil {
		return result, nil
	}
	view := instanceViewOf(state)
	if state.InstanceID != "" && state.Region != "" {
		ctx, cancel := stdcontext.WithTimeout(stdcontext.Background(), 45*time.Second)
		defer cancel()
		remote, queryErr := command.Resource.DescribeInstance(ctx, state.Region, state.InstanceID)
		if queryErr != nil {
			result["cloud"] = map[string]any{
				"present": nil,
				"state":   nil,
				"error":   queryErr.Error(),
			}
		} else if remote == nil {
			result["cloud"] = map[string]any{"present": false, "state": "NOT_FOUND", "reclaimed": true}
			view.CloudState = "NOT_FOUND"
		} else {
			view.CloudState = remote.State
			if remote.IP != "" {
				view.IP = remote.IP
			}
			result["cloud"] = map[string]any{"present": true, "state": remote.State, "reclaimed": false}
			result["active"] = remote.State == "RUNNING" &&
				proxyState.State == "running" &&
				proxyState.InstanceID == state.InstanceID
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
	ctx, cancel := stdcontext.WithTimeout(stdcontext.Background(), 4*time.Minute)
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
	if describeErr != nil {
		cloudErrors = append(cloudErrors, "查询实例："+describeErr.Error())
	}
	terminated := describeErr == nil && (remote == nil || remote.State == "TERMINATED")
	if describeErr == nil && remote != nil && remote.State != "TERMINATED" {
		if err := command.Resource.TerminateInstance(ctx, state.Region, state.InstanceID); err != nil {
			cloudErrors = append(cloudErrors, "终止实例："+err.Error())
		} else if err := command.Resource.WaitForTerminated(ctx, state.Region, state.InstanceID); err != nil {
			cloudErrors = append(cloudErrors, "等待实例终止："+err.Error())
		} else {
			terminated = true
		}
	}
	groupDeleted := false
	var groupError error
	if terminated && state.SecurityGroup != "" && state.SecurityGroupOwned {
		for attempt := 0; attempt < 20; attempt++ {
			if err := command.Resource.DeleteSecurityGroup(ctx, state.Region, state.SecurityGroup); err == nil {
				groupDeleted = true
				groupError = nil
				_ = removeIfExists(command.securityGroupRecordPath(state.Region))
				break
			} else {
				groupError = err
			}
			select {
			case <-ctx.Done():
				groupError = ctx.Err()
				goto groupCleanupDone
			case <-time.After(2 * time.Second):
			}
		}
	}
groupCleanupDone:
	result := map[string]any{
		"stopped": proxyStopped,
		"proxy":   proxyViewOf(proxyState{State: "stopped"}),
		"instance": map[string]any{
			"id":                  state.InstanceID,
			"region":              state.Region,
			"terminated":          terminated,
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
		for _, path := range []string{command.Paths.StateFile, command.Paths.ProxyStatus} {
			if removeErr := removeIfExists(path); removeErr != nil {
				return result, failDetails("STATE_REMOVE_FAILED", "云资源已清理，但本地状态文件删除失败。", map[string]any{
					"path":  path,
					"error": removeErr.Error(),
				})
			}
		}
	} else {
		_ = saveMachineState(command.Paths.StateFile, state)
	}
	var cloudError error
	if len(cloudErrors) > 0 {
		cloudError = failDetails("INSTANCE_CLEANUP_FAILED", "云端资源清理未完成。", result)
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
	if err := command.reconcilePendingRuns(ctx); err != nil {
		return err
	}
	records, err := loadPendingRuns(command.Paths.StateDir)
	if err != nil {
		return err
	}
	for _, record := range records {
		instanceID, found, queryErr := command.reconcilePendingRun(ctx, record, 10*time.Second)
		if queryErr != nil {
			if record.SecurityGroupOwned {
				_ = command.saveSecurityGroupRecord(record.Region, record.SecurityGroup)
			}
			return failDetails(
				"PENDING_RUN_QUERY_FAILED",
				fmt.Sprintf("无法核对待确认实例记录 %s，云资源保持原状。", record.RunID),
				map[string]any{
					"run_id":         record.RunID,
					"pending_file":   pendingRunPath(command.Paths.StateDir, record.RunID),
					"security_group": record.SecurityGroup,
					"error":          queryErr.Error(),
				},
			)
		}
		if !found {
			if record.SecurityGroupOwned {
				if deleteErr := command.Resource.DeleteSecurityGroup(ctx, record.Region, record.SecurityGroup); deleteErr != nil {
					return fail("SECURITY_GROUP_DELETE_FAILED", "待确认实例不存在，安全组删除失败：%v", deleteErr)
				}
				_ = removeIfExists(command.securityGroupRecordPath(record.Region))
			}
			if err := removePendingRun(command.Paths.StateDir, record.RunID); err != nil {
				return fail("PENDING_RUN_REMOVE_FAILED", "无法删除已失效的待确认记录：%v", err)
			}
			continue
		}
		state := &machineState{
			InstanceID:         instanceID,
			Name:               record.InstanceName,
			Region:             record.Region,
			Zone:               record.Zone,
			User:               record.SSHUser,
			SSHPort:            record.SSHPort,
			Password:           record.Password,
			SecurityGroup:      record.SecurityGroup,
			SecurityGroupOwned: record.SecurityGroupOwned,
			InstanceType:       record.InstanceType,
			ImageID:            record.ImageID,
			Arch:               record.Arch,
			PriceHour:          record.Hourly,
			Created:            record.CreatedAt,
			SSHSource:          record.SSHSource,
		}
		if err := saveMachineState(command.Paths.StateFile, state); err != nil {
			return err
		}
		if err := removeIfExists(command.securityGroupRecordPath(record.Region)); err != nil {
			return fail("SECURITY_GROUP_RECORD_REMOVE_FAILED", "无法删除已接管实例的安全组记录：%v", err)
		}
		if err := removePendingRun(command.Paths.StateDir, record.RunID); err != nil {
			return fail("PENDING_RUN_REMOVE_FAILED", "无法删除已核对的待确认记录：%v", err)
		}
	}
	return nil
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
	checks = append(checks, map[string]any{
		"name":  "state_dir",
		"ok":    ensureErr == nil && statErr == nil && info.IsDir() && (info.Mode().Perm()&0o077) == 0,
		"value": command.Paths.StateDir,
	})
	if ensureErr != nil {
		checks[len(checks)-1]["error"] = ensureErr.Error()
	}
	credentials := credentialStatus(command.Options.CredentialsPath)
	credentialsOK := boolValue(credentials["configured"])
	if path, ok := credentials["path"].(string); ok {
		info, err := os.Stat(path)
		credentialsOK = err == nil && info.Mode().IsRegular() && info.Mode().Perm()&0o077 == 0
	}
	checks = append(checks, map[string]any{
		"name":  "credentials",
		"ok":    credentialsOK,
		"value": credentials,
	})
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
	return map[string]any{
		"ready":     ready,
		"checks":    checks,
		"state_dir": command.Paths.StateDir,
	}, nil
}

func boolValue(value any) bool {
	converted, ok := value.(bool)
	return ok && converted
}

func defaultIfEmpty(value, fallback string) string {
	if value == "" {
		return fallback
	}
	return value
}

func (command *commandContext) logs() (any, error) {
	path := command.Paths.ProxyLog
	info, err := os.Stat(path)
	if os.IsNotExist(err) {
		return map[string]any{"path": path, "text": "", "following": false}, nil
	}
	if err != nil {
		return nil, fail("LOG_READ_FAILED", "无法读取代理日志：%v", err)
	}
	if info.Size() > maxProxyLogSize {
		return nil, fail("LOG_TOO_LARGE", "代理日志超过 4 MiB，请先手动轮转：%s", path)
	}
	content, err := os.ReadFile(path)
	if err != nil {
		return nil, fail("LOG_READ_FAILED", "无法读取代理日志：%v", err)
	}
	lines := strings.Split(strings.TrimRight(string(content), "\n"), "\n")
	if command.Options.Lines <= 0 {
		command.Options.Lines = 200
	}
	if len(lines) > command.Options.Lines {
		lines = lines[len(lines)-command.Options.Lines:]
	}
	return map[string]any{
		"path":      path,
		"text":      strings.Join(lines, "\n"),
		"following": false,
	}, nil
}

func streamLogs(path string, lines int, output io.Writer) error {
	content, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	if len(content) == 0 {
		return nil
	}
	parts := strings.Split(strings.TrimRight(string(content), "\n"), "\n")
	if lines <= 0 {
		lines = 200
	}
	if len(parts) > lines {
		parts = parts[len(parts)-lines:]
	}
	if _, err := io.WriteString(output, strings.Join(parts, "\n")+"\n"); err != nil {
		return err
	}
	return nil
}

func followLogs(path string, lines int, output io.Writer) error {
	handle, err := openLogForFollow(path)
	if err != nil {
		return err
	}
	defer handle.Close()
	if _, err := output.Write(nil); err != nil {
		return err
	}
	if err := streamLogs(path, lines, output); err != nil {
		return err
	}
	info, err := handle.Stat()
	if err != nil {
		return err
	}
	offset := info.Size()
	for {
		time.Sleep(250 * time.Millisecond)
		var streamed int64
		handle, streamed, err = readAppendedLog(handle, path, offset, output)
		if err != nil {
			return err
		}
		offset += streamed
	}
}

func openLogForFollow(path string) (*os.File, error) {
	handle, err := os.Open(path)
	if err == nil {
		return handle, nil
	}
	if !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	createHandle, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return nil, err
	}
	if err := createHandle.Close(); err != nil {
		return nil, err
	}
	return os.Open(path)
}

func readAppendedLog(handle *os.File, path string, offset int64, output io.Writer) (*os.File, int64, error) {
	pathInfo, err := os.Stat(path)
	if errors.Is(err, os.ErrNotExist) {
		return handle, 0, nil
	}
	if err != nil {
		return handle, 0, err
	}
	handleInfo, err := handle.Stat()
	if err != nil {
		return handle, 0, err
	}
	if !os.SameFile(handleInfo, pathInfo) || pathInfo.Size() < offset {
		if err := handle.Close(); err != nil {
			return nil, 0, err
		}
		newHandle, err := os.Open(path)
		if err != nil {
			return nil, 0, err
		}
		content, err := io.ReadAll(newHandle)
		if err != nil {
			_ = newHandle.Close()
			return nil, 0, err
		}
		if _, err := output.Write(content); err != nil {
			_ = newHandle.Close()
			return nil, 0, err
		}
		return newHandle, int64(len(content)), nil
	}
	if pathInfo.Size() == offset {
		return handle, 0, nil
	}
	if _, err := handle.Seek(offset, io.SeekStart); err != nil {
		return handle, 0, err
	}
	written, err := io.Copy(output, handle)
	if err != nil {
		return handle, written, err
	}
	if written == 0 {
		time.Sleep(250 * time.Millisecond)
	}
	return handle, written, nil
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
	if command == "plan" || command == "up" || command == "doctor" {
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
	if options.MaxHourly < 0 {
		return fail("MAX_HOURLY_INVALID", "--max-hourly 必须大于零。")
	}
	if options.Lines < 0 {
		return fail("LOG_LINES_INVALID", "--lines 必须大于零。")
	}
	return nil
}
