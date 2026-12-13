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

// ErrInstanceNotFound 表示腾讯云明确返回实例不存在。
var ErrInstanceNotFound = errors.New("腾讯云实例不存在")

// ErrInstanceUnconfirmed 表示腾讯云成功响应但没有返回目标实例的记录，实例状态无法确认。
// 该错误与 ErrInstanceNotFound 分开：后者是云 API 明确报告实例不存在，
// 前者只是这次查询没有结果，调用方必须保留本地状态并重新核对。
var ErrInstanceUnconfirmed = errors.New("腾讯云实例状态无法确认")

type Credentials struct {
	SecretID  string
	SecretKey string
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
	ID        string            `json:"id"`
	State     string            `json:"state"`
	IP        string            `json:"ip,omitempty"`
	Name      string            `json:"name,omitempty"`
	RunID     string            `json:"run_id,omitempty"`
	Tags      map[string]string `json:"tags,omitempty"`
	ManagedBy string            `json:"managed_by,omitempty"`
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
	CreateSecurityGroup(context.Context, string, string, string, int) (string, error)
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
