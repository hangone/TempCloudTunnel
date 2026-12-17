package cloud

import (
	"context"
	"errors"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	tcerr "github.com/tencentcloud/tencentcloud-sdk-go/tencentcloud/common/errors"
)

func TestWaitForInstanceIPHonorsShorterContextDeadline(t *testing.T) {
	describe := func(context.Context, string, string) (*RemoteInstance, error) {
		return &RemoteInstance{ID: "ins-1", State: "PENDING"}, nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 40*time.Millisecond)
	defer cancel()
	started := time.Now()
	_, err := waitForInstanceIP(ctx, "ap-guangzhou", "ins-1", describe, time.Hour, 5*time.Millisecond, nil)
	elapsed := time.Since(started)
	if err == nil {
		t.Fatal("等待窗口耗尽后返回了 nil")
	}
	if elapsed > 2*time.Second {
		t.Fatalf("等待耗时 %s，未使用上下文期限", elapsed)
	}
	if strings.Contains(err.Error(), "1h0m0s") {
		t.Fatalf("错误文本使用了固定超时上限：%v", err)
	}
	if !strings.Contains(err.Error(), "未获得公网 IP") {
		t.Fatalf("错误文本缺少就绪说明：%v", err)
	}
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("错误 = %v，期望保留 context.DeadlineExceeded", err)
	}
}

func TestWaitForInstanceIPWrapsNotFoundAfterGrace(t *testing.T) {
	calls := 0
	describe := func(context.Context, string, string) (*RemoteInstance, error) {
		calls++
		return nil, ErrInstanceNotFound
	}
	started := time.Now()
	_, err := waitForInstanceIPWithGrace(
		context.Background(),
		"ap-guangzhou",
		"ins-1",
		describe,
		2*time.Second,
		time.Millisecond,
		20*time.Millisecond,
		nil,
	)
	elapsed := time.Since(started)
	if !errors.Is(err, ErrInstanceNotFound) {
		t.Fatalf("错误 = %v，期望可识别 ErrInstanceNotFound", err)
	}
	if !strings.Contains(err.Error(), "已不存在") {
		t.Fatalf("错误文本缺少实例不存在说明：%v", err)
	}
	if calls < 2 {
		t.Fatalf("宽限期内只查询 %d 次，未继续轮询", calls)
	}
	if elapsed < 15*time.Millisecond || elapsed > time.Second {
		t.Fatalf("宽限期等待耗时 %s，不符合预期", elapsed)
	}
}

func TestWaitForInstanceIPUsesShorterInternalTimeout(t *testing.T) {
	describe := func(context.Context, string, string) (*RemoteInstance, error) {
		return &RemoteInstance{ID: "ins-1", State: "PENDING"}, nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Hour)
	defer cancel()
	started := time.Now()
	_, err := waitForInstanceIP(ctx, "ap-guangzhou", "ins-1", describe, 30*time.Millisecond, 5*time.Millisecond, nil)
	if err == nil {
		t.Fatal("等待窗口耗尽后返回了 nil")
	}
	if elapsed := time.Since(started); elapsed > 2*time.Second {
		t.Fatalf("等待耗时 %s，未使用内部超时上限", elapsed)
	}
	if errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("内部超时不应标记为上下文期限：%v", err)
	}
	if !strings.Contains(err.Error(), "30ms") || strings.Contains(err.Error(), "1h0m0s") {
		t.Fatalf("错误文本使用了错误的时间上限：%v", err)
	}
}

func TestWaitForTerminationHonorsShorterContextDeadline(t *testing.T) {
	describe := func(context.Context, string, string) (*RemoteInstance, error) {
		return &RemoteInstance{ID: "ins-1", State: "PENDING"}, nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 40*time.Millisecond)
	defer cancel()
	started := time.Now()
	err := waitForTermination(ctx, "ap-guangzhou", "ins-1", describe, time.Hour, 5*time.Millisecond)
	if err == nil {
		t.Fatal("等待窗口耗尽后返回了 nil")
	}
	if elapsed := time.Since(started); elapsed > 2*time.Second {
		t.Fatalf("等待耗时 %s，未使用上下文期限", elapsed)
	}
	if strings.Contains(err.Error(), "1h0m0s") {
		t.Fatalf("错误文本使用了固定超时上限：%v", err)
	}
	if !strings.Contains(err.Error(), "未终止") {
		t.Fatalf("错误文本缺少终止说明：%v", err)
	}
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("错误 = %v，期望保留 context.DeadlineExceeded", err)
	}
}

func TestWaitForInstanceIPNotFoundGraceDuration(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		started := time.Now()
		calls := 0
		describe := func(context.Context, string, string) (*RemoteInstance, error) {
			calls++
			return nil, ErrInstanceNotFound
		}
		_, err := waitForInstanceIP(context.Background(), "ap-guangzhou", "ins-1", describe, time.Hour, time.Second, nil)
		if !errors.Is(err, ErrInstanceNotFound) {
			t.Fatalf("错误 = %v，期望可识别 ErrInstanceNotFound", err)
		}
		if elapsed := time.Since(started); elapsed != instanceNotFoundGrace {
			t.Fatalf("宽限期耗时 %s，期望 %s", elapsed, instanceNotFoundGrace)
		}
		if expectedCalls := int(instanceNotFoundGrace/time.Second) + 1; calls != expectedCalls {
			t.Fatalf("宽限期内查询 %d 次，期望 %d 次", calls, expectedCalls)
		}
	})
}

func TestWaitForInstanceIPNotFoundWithinGraceThenSucceeds(t *testing.T) {
	results := []struct {
		instance *RemoteInstance
		err      error
	}{
		{err: ErrInstanceNotFound},
		{err: ErrInstanceNotFound},
		{instance: &RemoteInstance{ID: "ins-1", State: "PENDING"}},
		{instance: &RemoteInstance{ID: "ins-1", State: "RUNNING", IP: "203.0.113.10"}},
	}
	calls := 0
	describe := func(context.Context, string, string) (*RemoteInstance, error) {
		result := results[calls]
		calls++
		return result.instance, result.err
	}
	var states []string
	instance, err := waitForInstanceIPWithGrace(
		context.Background(),
		"ap-guangzhou",
		"ins-1",
		describe,
		time.Second,
		time.Millisecond,
		50*time.Millisecond,
		func(state string) { states = append(states, state) },
	)
	if err != nil {
		t.Fatalf("宽限期内恢复返回错误：%v", err)
	}
	if instance.IP != "203.0.113.10" || calls != len(results) {
		t.Fatalf("实例 = %#v，查询次数 = %d", instance, calls)
	}
	if len(states) != 2 || states[0] != "PENDING" || states[1] != "RUNNING" {
		t.Fatalf("状态回调 = %v，期望 [PENDING RUNNING]", states)
	}
}

func TestWaitForInstanceIPRetriesTransientErrors(t *testing.T) {
	results := []struct {
		instance *RemoteInstance
		err      error
	}{
		{err: &tcerr.TencentCloudSDKError{Code: "ClientError.NetworkError"}},
		{err: &tcerr.TencentCloudSDKError{Code: "RequestLimitExceeded"}},
		{err: ErrInstanceUnconfirmed},
		{instance: &RemoteInstance{ID: "ins-1", State: "RUNNING", IP: "203.0.113.10"}},
	}
	calls := 0
	describe := func(context.Context, string, string) (*RemoteInstance, error) {
		result := results[calls]
		calls++
		return result.instance, result.err
	}
	instance, err := waitForInstanceIPWithGrace(
		context.Background(),
		"ap-guangzhou",
		"ins-1",
		describe,
		time.Second,
		time.Millisecond,
		time.Minute,
		nil,
	)
	if err != nil {
		t.Fatalf("瞬态错误后恢复返回错误：%v", err)
	}
	if instance.IP != "203.0.113.10" || calls != len(results) {
		t.Fatalf("实例 = %#v，查询次数 = %d", instance, calls)
	}
}

func TestWaitForInstanceIPStopsOnPermanentError(t *testing.T) {
	calls := 0
	describe := func(context.Context, string, string) (*RemoteInstance, error) {
		calls++
		return nil, &tcerr.TencentCloudSDKError{Code: "AuthFailure.SecretIdNotFound"}
	}
	_, err := waitForInstanceIPWithGrace(
		context.Background(),
		"ap-guangzhou",
		"ins-1",
		describe,
		time.Second,
		time.Millisecond,
		time.Second,
		nil,
	)
	if err == nil {
		t.Fatal("永久错误返回了 nil")
	}
	if calls != 1 {
		t.Fatalf("永久错误查询 %d 次，期望立即返回", calls)
	}
}

func TestWaitForInstanceIPTerminalStateStopsImmediately(t *testing.T) {
	for _, state := range []string{"LAUNCH_FAILED", "TERMINATED", "TERMINATING", "STOPPED", "SHUTDOWN"} {
		t.Run(state, func(t *testing.T) {
			calls := 0
			describe := func(context.Context, string, string) (*RemoteInstance, error) {
				calls++
				return &RemoteInstance{ID: "ins-1", State: state}, nil
			}
			started := time.Now()
			_, err := waitForInstanceIPWithGrace(
				context.Background(),
				"ap-guangzhou",
				"ins-1",
				describe,
				time.Hour,
				time.Millisecond,
				time.Minute,
				nil,
			)
			if err == nil || !strings.Contains(err.Error(), state) {
				t.Fatalf("错误 = %v，期望包含状态 %s", err, state)
			}
			if calls != 1 || time.Since(started) > time.Second {
				t.Fatalf("查询次数 = %d，耗时 = %s，未立即停止", calls, time.Since(started))
			}
		})
	}
}

func TestWaitForInstanceIPHonorsContextCancel(t *testing.T) {
	t.Run("取消开始前的等待", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		calls := 0
		describe := func(context.Context, string, string) (*RemoteInstance, error) {
			calls++
			return &RemoteInstance{State: "PENDING"}, nil
		}
		_, err := waitForInstanceIP(ctx, "ap-guangzhou", "ins-1", describe, time.Hour, time.Millisecond, nil)
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("错误 = %v，期望 context.Canceled", err)
		}
		if calls != 0 {
			t.Fatalf("已取消上下文仍查询 %d 次", calls)
		}
	})

	t.Run("查询期间取消", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		calls := 0
		describe := func(context.Context, string, string) (*RemoteInstance, error) {
			calls++
			cancel()
			return &RemoteInstance{State: "PENDING"}, nil
		}
		_, err := waitForInstanceIP(ctx, "ap-guangzhou", "ins-1", describe, time.Hour, time.Millisecond, nil)
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("错误 = %v，期望 context.Canceled", err)
		}
		if calls != 1 {
			t.Fatalf("取消后查询次数 = %d，期望 1", calls)
		}
	})
}
