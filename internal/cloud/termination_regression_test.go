package cloud

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	cvm "github.com/tencentcloud/tencentcloud-sdk-go/tencentcloud/cvm/v20170312"
)

// TestDescribeInstanceSelectsMatchingInstance 验证 selectInstance 取到匹配 ID 的实例。
func TestDescribeInstanceSelectsMatchingInstance(t *testing.T) {
	otherID := "ins-other"
	targetID := "ins-target"
	set := []*cvm.Instance{
		{InstanceId: &otherID, InstanceState: stringPtr("RUNNING")},
		{InstanceId: &targetID, InstanceState: stringPtr("RUNNING")},
	}

	instance, err := selectInstance(set, targetID)
	if err != nil {
		t.Fatalf("selectInstance 返回错误：%v", err)
	}
	if instance.ID != targetID || instance.State != "RUNNING" {
		t.Fatalf("取到的实例 = %#v，期望 ID %s 状态 RUNNING", instance, targetID)
	}
}

// TestSelectInstanceEmptySetIsUnconfirmed 验证空 InstanceSet 不再返回 nil, nil。
func TestSelectInstanceEmptySetIsUnconfirmed(t *testing.T) {
	instance, err := selectInstance(nil, "ins-missing")
	if instance != nil {
		t.Fatalf("空集合返回了实例：%#v", instance)
	}
	if !errors.Is(err, ErrInstanceUnconfirmed) {
		t.Fatalf("空集合错误 = %v，期望 ErrInstanceUnconfirmed", err)
	}
	if errors.Is(err, ErrInstanceNotFound) {
		t.Fatalf("空集合被当成实例不存在：%v", err)
	}
	if errors.Is(err, ErrInstanceUnconfirmed) && !strings.Contains(err.Error(), "无法确认") {
		t.Fatalf("错误文本缺少中文说明：%v", err)
	}
}

// TestSelectInstanceNoMatchingIDIsUnconfirmed 验证集合非空但没有目标 ID 时也返回未确认。
func TestSelectInstanceNoMatchingIDIsUnconfirmed(t *testing.T) {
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
	if !errors.Is(err, ErrInstanceUnconfirmed) {
		t.Fatalf("无匹配 ID 错误 = %v，期望 ErrInstanceUnconfirmed", err)
	}
}

// TestTerminationConfirmedMatrix 覆盖终止判定的每种输入。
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
		{name: "正在运行", instance: &RemoteInstance{State: "RUNNING"}},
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

// TestWaitForTerminationRejectsUnconfirmed 验证未确认结果不会被当成终止成功。
func TestWaitForTerminationRejectsUnconfirmed(t *testing.T) {
	describe := func(context.Context, string, string) (*RemoteInstance, error) {
		return nil, ErrInstanceUnconfirmed
	}
	err := waitForTermination(context.Background(), "ap-guangzhou", "ins-1", describe, time.Minute, time.Millisecond)
	if err == nil {
		t.Fatal("未确认结果返回 nil")
	}
	if !errors.Is(err, ErrInstanceUnconfirmed) {
		t.Fatalf("错误 = %v，期望可识别 ErrInstanceUnconfirmed", err)
	}
}

// TestWaitForTerminationRejectsUnexpectedNil 验证 nil 实例不会被当成终止成功。
func TestWaitForTerminationRejectsUnexpectedNil(t *testing.T) {
	describe := func(context.Context, string, string) (*RemoteInstance, error) {
		return nil, nil
	}
	err := waitForTermination(context.Background(), "ap-guangzhou", "ins-1", describe, time.Minute, time.Millisecond)
	if !errors.Is(err, ErrInstanceUnconfirmed) {
		t.Fatalf("错误 = %v，期望可识别 ErrInstanceUnconfirmed", err)
	}
}

// TestWaitForTerminationAcceptsTerminatedAndNotFound 验证两种明确的终止成功路径。
func TestWaitForTerminationAcceptsTerminatedAndNotFound(t *testing.T) {
	t.Run("TERMINATED", func(t *testing.T) {
		describe := func(context.Context, string, string) (*RemoteInstance, error) {
			return &RemoteInstance{State: "TERMINATED"}, nil
		}
		if err := waitForTermination(context.Background(), "ap-guangzhou", "ins-1", describe, time.Minute, time.Millisecond); err != nil {
			t.Fatalf("TERMINATED 返回错误：%v", err)
		}
	})

	t.Run("NOT_FOUND", func(t *testing.T) {
		describe := func(context.Context, string, string) (*RemoteInstance, error) {
			return nil, ErrInstanceNotFound
		}
		if err := waitForTermination(context.Background(), "ap-guangzhou", "ins-1", describe, time.Minute, time.Millisecond); err != nil {
			t.Fatalf("ErrInstanceNotFound 返回错误：%v", err)
		}
	})
}

// TestWaitForInstanceIPRejectsUnconfirmed 验证未确认结果直接失败，不会继续轮询到拿到 nil。
func TestWaitForInstanceIPRejectsUnconfirmed(t *testing.T) {
	describe := func(context.Context, string, string) (*RemoteInstance, error) {
		return nil, ErrInstanceUnconfirmed
	}
	_, err := waitForInstanceIP(context.Background(), "ap-guangzhou", "ins-1", describe, time.Minute, time.Millisecond, nil)
	if err == nil {
		t.Fatal("未确认结果返回 nil")
	}
	if !errors.Is(err, ErrInstanceUnconfirmed) {
		t.Fatalf("错误 = %v，期望可识别 ErrInstanceUnconfirmed", err)
	}
}

func stringPtr(value string) *string {
	return &value
}
