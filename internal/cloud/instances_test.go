package cloud

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	tcerr "github.com/tencentcloud/tencentcloud-sdk-go/tencentcloud/common/errors"
	cvm "github.com/tencentcloud/tencentcloud-sdk-go/tencentcloud/cvm/v20170312"
)

func sdkInstance(id, zone string) *cvm.Instance {
	instanceType := "S5.MEDIUM4"
	chargeType := SpotChargeType
	restrictState := "NORMAL"
	latestOperation := "RunInstances"
	latestOperationState := "SUCCESS"
	ip := "203.0.113.10"
	sgID := "sg-test"
	ipv6 := "2001:db8::10"
	return &cvm.Instance{
		Placement:            &cvm.Placement{Zone: &zone},
		InstanceId:           &id,
		InstanceState:        stringPtr("RUNNING"),
		InstanceName:         stringPtr("tct-" + id),
		InstanceType:         &instanceType,
		InstanceChargeType:   &chargeType,
		RestrictState:        &restrictState,
		PublicIpAddresses:    []*string{&ip},
		SecurityGroupIds:     []*string{&sgID},
		LatestOperation:      &latestOperation,
		LatestOperationState: &latestOperationState,
		IPv6Addresses:        []*string{&ipv6},
		Tags: []*cvm.Tag{
			{Key: stringPtr("ManagedBy"), Value: stringPtr("tct")},
			{Key: stringPtr("TCTRunID"), Value: stringPtr("run-1")},
		},
	}
}

func TestListInstancesPagedWithoutTotalCount(t *testing.T) {
	firstPage := make([]*cvm.Instance, 0, instancePageSize)
	for index := range instancePageSize {
		firstPage = append(firstPage, sdkInstance(fmt.Sprintf("ins-%03d", index), "ap-guangzhou-3"))
	}
	secondPage := []*cvm.Instance{sdkInstance("ins-last", "ap-guangzhou-6")}
	var offsets []int64
	var limits []int64
	calls := 0
	request := newListInstancesRequest()
	instances, err := listInstancesPaged(context.Background(), request, func(_ context.Context, request *cvm.DescribeInstancesRequest) (*cvm.DescribeInstancesResponse, error) {
		calls++
		offsets = append(offsets, value(request.Offset))
		limits = append(limits, value(request.Limit))
		set := secondPage
		if calls == 1 {
			set = firstPage
		}
		return &cvm.DescribeInstancesResponse{Response: &cvm.DescribeInstancesResponseParams{InstanceSet: set}}, nil
	})
	if err != nil {
		t.Fatalf("分页查询失败：%v", err)
	}
	if calls != 2 || len(offsets) != 2 || offsets[0] != 0 || offsets[1] != instancePageSize {
		t.Fatalf("分页调用 = %d，offsets = %v", calls, offsets)
	}
	if limits[0] != instancePageSize || limits[1] != instancePageSize {
		t.Fatalf("分页 Limit = %v", limits)
	}
	if len(instances) != instancePageSize+1 {
		t.Fatalf("实例数量 = %d，期望 %d", len(instances), instancePageSize+1)
	}
	last := instances[len(instances)-1]
	if last.ID != "ins-last" || last.Zone != "ap-guangzhou-6" || last.IP != "203.0.113.10" ||
		last.InstanceType != "S5.MEDIUM4" || last.InstanceChargeType != SpotChargeType ||
		last.RestrictState != "NORMAL" || len(last.SecurityGroupIds) != 1 || last.SecurityGroupIds[0] != "sg-test" ||
		last.LatestOperation != "RunInstances" || last.LatestOperationState != "SUCCESS" ||
		len(last.IPv6Addresses) != 1 || last.IPv6Addresses[0] != "2001:db8::10" ||
		last.Tags["ManagedBy"] != "tct" || last.RunID != "run-1" || last.ManagedBy != "tct" {
		t.Fatalf("分页转换字段不完整：%#v", last)
	}
}

func TestListInstancesPagedStopsAtKnownTotalCount(t *testing.T) {
	page := make([]*cvm.Instance, 0, instancePageSize)
	for index := range instancePageSize {
		page = append(page, sdkInstance(fmt.Sprintf("ins-%03d", index), "ap-guangzhou-3"))
	}
	total := int64(instancePageSize)
	calls := 0
	request := newListInstancesRequest()
	instances, err := listInstancesPaged(context.Background(), request, func(context.Context, *cvm.DescribeInstancesRequest) (*cvm.DescribeInstancesResponse, error) {
		calls++
		return &cvm.DescribeInstancesResponse{Response: &cvm.DescribeInstancesResponseParams{
			InstanceSet: page,
			TotalCount:  &total,
		}}, nil
	})
	if err != nil || calls != 1 || len(instances) != instancePageSize {
		t.Fatalf("calls=%d instances=%d err=%v", calls, len(instances), err)
	}
}

func TestListInstancesPagedStopsAtPageLimit(t *testing.T) {
	page := make([]*cvm.Instance, 0, instancePageSize)
	for index := range instancePageSize {
		page = append(page, sdkInstance(fmt.Sprintf("ins-%03d", index), "ap-guangzhou-3"))
	}
	calls := 0
	request := newListInstancesRequest()
	_, err := listInstancesPaged(context.Background(), request, func(context.Context, *cvm.DescribeInstancesRequest) (*cvm.DescribeInstancesResponse, error) {
		calls++
		return &cvm.DescribeInstancesResponse{Response: &cvm.DescribeInstancesResponseParams{InstanceSet: page}}, nil
	})
	if err != nil {
		t.Fatalf("无 TotalCount 满页查询失败：%v", err)
	}
	if calls != maxInstancePages {
		t.Fatalf("满页无总数时调用 %d 次，期望上限 %d 次", calls, maxInstancePages)
	}
}

func TestListInstancesPagedRejectsNilResponse(t *testing.T) {
	request := newListInstancesRequest()
	_, err := listInstancesPaged(context.Background(), request, func(context.Context, *cvm.DescribeInstancesRequest) (*cvm.DescribeInstancesResponse, error) {
		return nil, nil
	})
	if !errors.Is(err, ErrInstanceUnconfirmed) {
		t.Fatalf("nil 响应错误 = %v，期望 ErrInstanceUnconfirmed", err)
	}
}

func TestListRequestFilters(t *testing.T) {
	listRequest := newListInstancesRequest()
	if len(listRequest.Filters) != 1 || value(listRequest.Filters[0].Name) != "tag:ManagedBy" ||
		len(listRequest.Filters[0].Values) != 1 || value(listRequest.Filters[0].Values[0]) != "tct" {
		t.Fatalf("ListInstances 过滤条件 = %#v", listRequest.Filters)
	}
	findRequest := newFindInstancesRequest("run-123")
	if len(findRequest.Filters) != 1 || value(findRequest.Filters[0].Name) != "tag:"+runIDTagKey ||
		len(findRequest.Filters[0].Values) != 1 || value(findRequest.Filters[0].Values[0]) != "run-123" {
		t.Fatalf("FindInstancesByRunID 过滤条件 = %#v", findRequest.Filters)
	}
}

func TestClassifyTerminateError(t *testing.T) {
	if err := classifyTerminateError("ins-1", nil); err != nil {
		t.Fatalf("nil 错误 = %v", err)
	}
	for _, code := range []string{
		"InvalidInstanceId.NotFound",
		"ResourceNotFound.InvalidInstanceIdNotFound",
		"UnsupportedOperation.InstanceStateTerminated",
		"UnsupportedOperation.InstanceStateTerminating",
	} {
		if err := classifyTerminateError("ins-1", &tcerr.TencentCloudSDKError{Code: code, Message: "m"}); err != nil {
			t.Fatalf("%s 未视为终止成功：%v", code, err)
		}
	}
	pending := &tcerr.TencentCloudSDKError{Code: "UnsupportedOperation.InstanceStatePending", Message: "pending"}
	err := classifyTerminateError("ins-1", pending)
	if !errors.Is(err, ErrInstanceTerminationPending) {
		t.Fatalf("Pending 错误 = %v，期望 ErrInstanceTerminationPending", err)
	}
	if !IsRetryableError(err) {
		t.Fatalf("Pending 错误未被判定为可重试：%v", err)
	}
	protected := &tcerr.TencentCloudSDKError{Code: "UnsupportedOperation.InstancesProtected", Message: "protected"}
	err = classifyTerminateError("ins-1", protected)
	if !errors.Is(err, ErrInstanceProtected) {
		t.Fatalf("保护错误 = %v，期望 ErrInstanceProtected", err)
	}
	if !strings.Contains(err.Error(), "ins-1") || !strings.Contains(err.Error(), "销毁保护") || !strings.Contains(err.Error(), protected.Error()) {
		t.Fatalf("保护错误文本不完整：%v", err)
	}
	other := &tcerr.TencentCloudSDKError{Code: "UnsupportedOperation.InstanceStateRunning", Message: "running"}
	if err := classifyTerminateError("ins-1", other); err != other {
		t.Fatalf("其他错误未原样返回：%v", err)
	}
	auth := &tcerr.TencentCloudSDKError{Code: "AuthFailure.UnauthorizedOperation", Message: "denied"}
	if err := classifyTerminateError("ins-1", auth); err != auth {
		t.Fatalf("鉴权错误未原样返回：%v", err)
	}
}

func TestClassifyDeleteSecurityGroupError(t *testing.T) {
	if err := classifyDeleteSecurityGroupError("sg-1", nil); err != nil {
		t.Fatalf("nil 错误 = %v", err)
	}
	for _, code := range []string{
		"InvalidSecurityGroupId.NotFound",
		"InvalidSecurityGroupID.NotFound",
		"ResourceNotFound",
		"ResourceNotFound.SecurityGroupNotFound",
	} {
		if err := classifyDeleteSecurityGroupError("sg-1", &tcerr.TencentCloudSDKError{Code: code, Message: "m"}); err != nil {
			t.Fatalf("%s 未视为删除成功：%v", code, err)
		}
	}
	for _, code := range []string{"ResourceInUse", "ResourceInUse.SecurityGroup"} {
		original := &tcerr.TencentCloudSDKError{Code: code, Message: "in use"}
		err := classifyDeleteSecurityGroupError("sg-1", original)
		if !errors.Is(err, ErrSecurityGroupInUse) {
			t.Fatalf("%s 错误 = %v，期望 ErrSecurityGroupInUse", code, err)
		}
		if !strings.Contains(err.Error(), "sg-1") || !strings.Contains(err.Error(), original.Error()) {
			t.Fatalf("%s 错误文本不完整：%v", code, err)
		}
	}
	auth := &tcerr.TencentCloudSDKError{Code: "AuthFailure.UnauthorizedOperation", Message: "denied"}
	if err := classifyDeleteSecurityGroupError("sg-1", auth); err != auth {
		t.Fatalf("鉴权错误未原样返回：%v", err)
	}
	invalid := &tcerr.TencentCloudSDKError{Code: "InvalidParameterValue", Message: "bad"}
	if err := classifyDeleteSecurityGroupError("sg-1", invalid); err != invalid {
		t.Fatalf("参数错误未原样返回：%v", err)
	}
}

func TestToRemoteInstanceGuardsNil(t *testing.T) {
	if got := toRemoteInstance(nil); got.ID != "" || got.State != "" || got.Tags != nil {
		t.Fatalf("nil 实例转换 = %#v", got)
	}
}
