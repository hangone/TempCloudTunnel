package cloud

import (
	"context"
	"errors"
	"fmt"
)

const (
	BootstrapRegion = "ap-guangzhou"
	SpotChargeType  = "SPOTPAID"
)

// ErrInstanceNotFound 表示腾讯云明确返回实例不存在，或成功响应中没有目标实例。
var ErrInstanceNotFound = errors.New("腾讯云实例不存在")

// ErrInstanceUnconfirmed 表示响应异常或解析失败，实例状态无法确认。
var ErrInstanceUnconfirmed = errors.New("腾讯云实例状态无法确认")

// ErrInstanceProtected 表示实例开启了销毁保护，无法通过 API 终止。
var ErrInstanceProtected = errors.New("腾讯云实例开启了销毁保护")

// ErrInstanceTerminationPending 表示实例仍处于创建中，终止请求需要稍后重试。
var ErrInstanceTerminationPending = errors.New("腾讯云实例正在创建，终止请求待重试")

// ErrSecurityGroupInUse 表示安全组仍被其他资源使用，可以稍后重试删除。
var ErrSecurityGroupInUse = errors.New("腾讯云安全组正在使用")

type Credentials struct {
	SecretID  string
	SecretKey string
	Token     string
}

type Candidate struct {
	Region       string  `json:"region"`
	Zone         string  `json:"zone"`
	InstanceType string  `json:"instance_type"`
	CPU          int64   `json:"cpu"`
	MemoryGB     int64   `json:"memory_gb"`
	Arch         string  `json:"arch,omitempty"`
	CPUKind      string  `json:"cpu_type,omitempty"`
	ImageID      string  `json:"image_id"`
	ImageName    string  `json:"image_name,omitempty"`
	Hourly       float64 `json:"hourly"`
	Stock        string  `json:"stock"`
}

type RemoteInstance struct {
	ID                    string            `json:"id"`
	State                 string            `json:"state"`
	IP                    string            `json:"ip,omitempty"`
	Name                  string            `json:"name,omitempty"`
	Zone                  string            `json:"zone,omitempty"`
	InstanceType          string            `json:"instance_type,omitempty"`
	InstanceChargeType    string            `json:"instance_charge_type,omitempty"`
	RestrictState         string            `json:"restrict_state,omitempty"`
	SecurityGroupIds      []string          `json:"security_group_ids,omitempty"`
	DisableApiTermination bool              `json:"disable_api_termination,omitempty"`
	LatestOperation       string            `json:"latest_operation,omitempty"`
	LatestOperationState  string            `json:"latest_operation_state,omitempty"`
	IPv6Addresses         []string          `json:"ipv6_addresses,omitempty"`
	RunID                 string            `json:"run_id,omitempty"`
	Tags                  map[string]string `json:"tags,omitempty"`
	ManagedBy             string            `json:"managed_by,omitempty"`
}

type CreateRequest struct {
	Zone              string
	InstanceType      string
	ImageID           string
	InstanceName      string
	Password          string
	SecurityGroupID   string
	ClientToken       string
	RunID             string
	InternetBandwidth int64
	MaxHourly         float64
}

type API interface {
	Regions(context.Context) ([]string, error)
	ScanRegion(context.Context, string, ScanOptions) ([]Candidate, error)
}

type ResourceAPI interface {
	DescribeInstance(context.Context, string, string) (*RemoteInstance, error)
	FindInstancesByRunID(context.Context, string, string) ([]RemoteInstance, error)
	ListInstances(context.Context, string) ([]RemoteInstance, error)
	CreateSecurityGroup(context.Context, string, string, string, int, string) (string, error)
	DeleteSecurityGroup(context.Context, string, string) error
	CreateInstance(context.Context, string, CreateRequest) (string, error)
	WaitForInstanceIP(context.Context, string, string, func(string)) (RemoteInstance, error)
	TerminateInstance(context.Context, string, string) error
	WaitForTerminated(context.Context, string, string) error
}

type ScanOptions struct {
	Zone         string
	InstanceType string
	ImageID      string
	MaxHourly    float64
}

type QueryError struct {
	Region  string `json:"region"`
	Code    string `json:"code"`
	Message string `json:"message"`
	Err     error  `json:"-"`
}

type ScanResult struct {
	Candidates []Candidate
	Errors     []QueryError
}

type ImageIncompatibleError struct {
	ImageID string
	Region  string
	Reason  string
}

func (err *ImageIncompatibleError) Error() string {
	if err.Region == "" {
		return fmt.Sprintf("镜像 %s 不可用：%s", err.ImageID, err.Reason)
	}
	return fmt.Sprintf("镜像 %s 在 %s 不可用：%s", err.ImageID, err.Region, err.Reason)
}

func IsImageIncompatible(err error) bool {
	var target *ImageIncompatibleError
	return errors.As(err, &target)
}
