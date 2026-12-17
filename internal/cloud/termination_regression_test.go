package cloud

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	tcerr "github.com/tencentcloud/tencentcloud-sdk-go/tencentcloud/common/errors"
	cvm "github.com/tencentcloud/tencentcloud-sdk-go/tencentcloud/cvm/v20170312"
)

func TestDescribeInstanceSelectsMatchingInstance(t *testing.T) {
	otherID := "ins-other"
	targetID := "ins-target"
	zone := "ap-guangzhou-3"
	instanceType := "S5.MEDIUM4"
	chargeType := SpotChargeType
	restrictState := "NORMAL"
	disableTermination := true
	latestOperation := "RunInstances"
	latestOperationState := "SUCCESS"
	name := "tct-test"
	ip := "203.0.113.10"
	ipv6 := "2001:db8::10"
	sgID := "sg-test"
	set := []*cvm.Instance{
		{InstanceId: &otherID, InstanceState: stringPtr("RUNNING")},
		{
			Placement:             &cvm.Placement{Zone: &zone},
			InstanceId:            &targetID,
			InstanceState:         stringPtr("RUNNING"),
			InstanceName:          &name,
			InstanceType:          &instanceType,
			InstanceChargeType:    &chargeType,
			RestrictState:         &restrictState,
			PublicIpAddresses:     []*string{stringPtr(""), &ip},
			SecurityGroupIds:      []*string{&sgID},
			DisableApiTermination: &disableTermination,
			LatestOperation:       &latestOperation,
			LatestOperationState:  &latestOperationState,
			IPv6Addresses:         []*string{&ipv6},
			Tags: []*cvm.Tag{
				{Key: stringPtr("ManagedBy"), Value: stringPtr("tct")},
				{Key: stringPtr("TCTRunID"), Value: stringPtr("run-test")},
			},
		},
	}

	instance, err := selectInstance(set, targetID)
	if err != nil {
		t.Fatalf("selectInstance 返回错误：%v", err)
	}
	if instance.ID != targetID || instance.State != "RUNNING" || instance.Name != name ||
		instance.Zone != zone || instance.InstanceType != instanceType ||
		instance.InstanceChargeType != chargeType || instance.RestrictState != restrictState ||
		!instance.DisableApiTermination || instance.LatestOperation != latestOperation ||
		instance.LatestOperationState != latestOperationState || instance.IP != ip ||
		len(instance.SecurityGroupIds) != 1 || instance.SecurityGroupIds[0] != sgID ||
		len(instance.IPv6Addresses) != 1 || instance.IPv6Addresses[0] != ipv6 ||
		instance.Tags["ManagedBy"] != "tct" || instance.RunID != "run-test" || instance.ManagedBy != "tct" {
		t.Fatalf("取到的实例字段不完整：%#v", instance)
	}
}

func TestSelectInstanceEmptySetIsNotFound(t *testing.T) {
	instance, err := selectInstance(nil, "ins-missing")
	if instance != nil {
		t.Fatalf("空集合返回了实例：%#v", instance)
	}
	if !errors.Is(err, ErrInstanceNotFound) {
		t.Fatalf("空集合错误 = %v，期望 ErrInstanceNotFound", err)
	}
	if errors.Is(err, ErrInstanceUnconfirmed) {
		t.Fatalf("空集合被当成状态未确认：%v", err)
	}
}

func TestSelectInstanceNoMatchingIDIsNotFound(t *testing.T) {
	otherID := "ins-other"
	set := []*cvm.Instance{
		nil,
		{InstanceId: nil},
		{InstanceId: &otherID, InstanceState: stringPtr("TERMINATED")},
	}

	instance, err := selectInstance(set, "ins-target")
	if instance != nil {
		t.Fatalf("无匹配 ID 返回了实例：%#v", instance)
	}
	if !errors.Is(err, ErrInstanceNotFound) {
		t.Fatalf("无匹配 ID 错误 = %v，期望 ErrInstanceNotFound", err)
	}
}

func TestSelectInstanceResponseClassification(t *testing.T) {
	if instance, err := selectInstanceResponse(nil, "ins-1"); instance != nil || !errors.Is(err, ErrInstanceUnconfirmed) {
		t.Fatalf("nil 响应 = %#v, %v，期望 ErrInstanceUnconfirmed", instance, err)
	}
	if instance, err := selectInstanceResponse(&cvm.DescribeInstancesResponse{}, "ins-1"); instance != nil || !errors.Is(err, ErrInstanceUnconfirmed) {
		t.Fatalf("空 Response = %#v, %v，期望 ErrInstanceUnconfirmed", instance, err)
	}
	zero := int64(0)
	response := &cvm.DescribeInstancesResponse{Response: &cvm.DescribeInstancesResponseParams{TotalCount: &zero}}
	if instance, err := selectInstanceResponse(response, "ins-1"); instance != nil || !errors.Is(err, ErrInstanceNotFound) {
		t.Fatalf("TotalCount=0 响应 = %#v, %v，期望 ErrInstanceNotFound", instance, err)
	}
	one := int64(1)
	response = &cvm.DescribeInstancesResponse{Response: &cvm.DescribeInstancesResponseParams{TotalCount: &one}}
	if instance, err := selectInstanceResponse(response, "ins-1"); instance != nil || !errors.Is(err, ErrInstanceNotFound) {
		t.Fatalf("无匹配记录响应 = %#v, %v，期望 ErrInstanceNotFound", instance, err)
	}
}

func TestTerminationConfirmedMatrix(t *testing.T) {
	cases := []struct {
		name      string
		instance  *RemoteInstance
		err       error
		confirmed bool
		wantErr   error
	}{
		{name: "明确不存在", err: ErrInstanceNotFound, confirmed: true},
		{name: "已终止状态", instance: &RemoteInstance{State: "TERMINATED"}, confirmed: true},
		{name: "启动失败状态", instance: &RemoteInstance{State: "LAUNCH_FAILED"}, confirmed: true},
		{name: "正在运行", instance: &RemoteInstance{State: "RUNNING"}},
		{name: "正在终止", instance: &RemoteInstance{State: "TERMINATING"}},
		{name: "状态未知", instance: &RemoteInstance{State: "UNKNOWN"}},
		{name: "未知状态字符串", instance: &RemoteInstance{State: ""}},
		{name: "查询未确认", err: ErrInstanceUnconfirmed, wantErr: ErrInstanceUnconfirmed},
		{name: "意外的 nil", instance: nil, wantErr: ErrInstanceUnconfirmed},
		{name: "其他查询错误", err: errors.New("网络错误"), wantErr: errors.New("网络错误")},
	}

	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			confirmed, err := terminationConfirmed(testCase.instance, testCase.err)
			if confirmed != testCase.confirmed {
				t.Fatalf("confirmed = %v，期望 %v", confirmed, testCase.confirmed)
			}
			switch {
			case testCase.wantErr == nil && err != nil:
				t.Fatalf("err = %v，期望 nil", err)
			case testCase.wantErr != nil && err == nil:
				t.Fatalf("err = nil，期望包含 %q", testCase.wantErr.Error())
			case testCase.wantErr != nil && !strings.Contains(err.Error(), testCase.wantErr.Error()):
				t.Fatalf("err = %v，期望包含 %q", err, testCase.wantErr.Error())
			}
		})
	}
}

func TestWaitForTerminationAcceptsTerminatedAndNotFound(t *testing.T) {
	cases := []struct {
		name     string
		instance *RemoteInstance
		err      error
	}{
		{name: "TERMINATED", instance: &RemoteInstance{State: "TERMINATED"}},
		{name: "LAUNCH_FAILED", instance: &RemoteInstance{State: "LAUNCH_FAILED"}},
		{name: "NOT_FOUND", err: ErrInstanceNotFound},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			describe := func(context.Context, string, string) (*RemoteInstance, error) {
				return testCase.instance, testCase.err
			}
			if err := waitForTermination(context.Background(), "ap-guangzhou", "ins-1", describe, time.Minute, time.Millisecond); err != nil {
				t.Fatalf("%s 返回错误：%v", testCase.name, err)
			}
		})
	}
}

func TestWaitForTerminationRetriesUnconfirmedUntilTimeout(t *testing.T) {
	calls := 0
	describe := func(context.Context, string, string) (*RemoteInstance, error) {
		calls++
		return nil, ErrInstanceUnconfirmed
	}
	err := waitForTermination(context.Background(), "ap-guangzhou", "ins-1", describe, 30*time.Millisecond, time.Millisecond)
	if err == nil {
		t.Fatal("未确认结果超时后返回 nil")
	}
	if !errors.Is(err, ErrInstanceUnconfirmed) {
		t.Fatalf("错误 = %v，期望可识别 ErrInstanceUnconfirmed", err)
	}
	if !strings.Contains(err.Error(), "未终止") {
		t.Fatalf("超时错误缺少终止说明：%v", err)
	}
	if calls < 2 {
		t.Fatalf("未确认结果只查询 %d 次，未重试", calls)
	}
}

func TestWaitForTerminationRetriesUnexpectedNilUntilTimeout(t *testing.T) {
	calls := 0
	describe := func(context.Context, string, string) (*RemoteInstance, error) {
		calls++
		return nil, nil
	}
	err := waitForTermination(context.Background(), "ap-guangzhou", "ins-1", describe, 25*time.Millisecond, time.Millisecond)
	if !errors.Is(err, ErrInstanceUnconfirmed) {
		t.Fatalf("错误 = %v，期望可识别 ErrInstanceUnconfirmed", err)
	}
	if calls < 2 {
		t.Fatalf("nil 实例只查询 %d 次，未重试", calls)
	}
}

func TestWaitForTerminationRetriesTransientErrors(t *testing.T) {
	results := []struct {
		instance *RemoteInstance
		err      error
	}{
		{err: &tcerr.TencentCloudSDKError{Code: "ClientError.NetworkError"}},
		{err: ErrInstanceUnconfirmed},
		{instance: &RemoteInstance{State: "RUNNING"}},
		{instance: &RemoteInstance{State: "TERMINATED"}},
	}
	calls := 0
	describe := func(context.Context, string, string) (*RemoteInstance, error) {
		result := results[calls]
		calls++
		return result.instance, result.err
	}
	if err := waitForTermination(context.Background(), "ap-guangzhou", "ins-1", describe, time.Second, time.Millisecond); err != nil {
		t.Fatalf("瞬态错误后终止失败：%v", err)
	}
	if calls != len(results) {
		t.Fatalf("查询次数 = %d，期望 %d", calls, len(results))
	}
}

func TestWaitForTerminationStopsOnPermanentError(t *testing.T) {
	calls := 0
	describe := func(context.Context, string, string) (*RemoteInstance, error) {
		calls++
		return nil, &tcerr.TencentCloudSDKError{Code: "AuthFailure.SecretIdNotFound"}
	}
	err := waitForTermination(context.Background(), "ap-guangzhou", "ins-1", describe, time.Second, time.Millisecond)
	if err == nil {
		t.Fatal("永久错误返回了 nil")
	}
	if calls != 1 {
		t.Fatalf("永久错误查询 %d 次，期望立即返回", calls)
	}
}

func TestWaitForTerminationHonorsContextCancel(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	calls := 0
	describe := func(context.Context, string, string) (*RemoteInstance, error) {
		calls++
		cancel()
		return &RemoteInstance{State: "RUNNING"}, nil
	}
	err := waitForTermination(ctx, "ap-guangzhou", "ins-1", describe, time.Hour, time.Millisecond)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("错误 = %v，期望 context.Canceled", err)
	}
	if calls != 1 {
		t.Fatalf("取消后仍查询 %d 次", calls)
	}
}

func TestWaitForInstanceIPRetriesUnconfirmedUntilTimeout(t *testing.T) {
	calls := 0
	describe := func(context.Context, string, string) (*RemoteInstance, error) {
		calls++
		return nil, ErrInstanceUnconfirmed
	}
	_, err := waitForInstanceIP(context.Background(), "ap-guangzhou", "ins-1", describe, 25*time.Millisecond, time.Millisecond, nil)
	if err == nil {
		t.Fatal("未确认结果超时后返回 nil")
	}
	if !errors.Is(err, ErrInstanceUnconfirmed) {
		t.Fatalf("错误 = %v，期望可识别 ErrInstanceUnconfirmed", err)
	}
	if calls < 2 {
		t.Fatalf("未确认结果只查询 %d 次，未重试", calls)
	}
}

func stringPtr(value string) *string {
	return &value
}
