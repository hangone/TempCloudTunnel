package proxy

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"
)

func TestSSHDialRetryableClassifiesErrors(t *testing.T) {
	cases := []struct {
		name string
		err  error
		want bool
	}{
		{"空错误", nil, false},
		{"取消", context.Canceled, false},
		{"超时", context.DeadlineExceeded, false},
		{"永久错误", permanentSSH(errors.New("SSH 密码为空")), false},
		{"认证失败", errors.New("ssh: handshake failed: unable to authenticate, attempted methods [none password]"), false},
		{"连接被拒绝", errors.New("dial tcp 203.0.113.10:22: connect: connection refused"), true},
		{"握手前断开", errors.New("ssh: handshake failed: EOF"), true},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			if got := SSHDialRetryable(testCase.err); got != testCase.want {
				t.Fatalf("SSHDialRetryable(%v) = %v，期望 %v", testCase.err, got, testCase.want)
			}
		})
	}
}

func TestRetrySSHConnectRetriesUntilSuccess(t *testing.T) {
	attempts := 0
	retried := 0
	err := retrySSHConnect(context.Background(), time.Millisecond, func(error) {
		retried++
	}, func() error {
		attempts++
		if attempts < 3 {
			return errors.New("dial tcp 203.0.113.10:22: connect: connection refused")
		}
		return nil
	})
	if err != nil {
		t.Fatalf("重试连接返回错误：%v", err)
	}
	if attempts != 3 || retried != 2 {
		t.Fatalf("尝试次数 = %d，回调次数 = %d，期望 3 和 2", attempts, retried)
	}
}

func TestRetrySSHConnectStopsOnPermanentError(t *testing.T) {
	attempts := 0
	err := retrySSHConnect(context.Background(), time.Millisecond, nil, func() error {
		attempts++
		return permanentSSH(errors.New("host key mismatch"))
	})
	if attempts != 1 {
		t.Fatalf("尝试次数 = %d，期望 1", attempts)
	}
	if !errors.Is(err, ErrSSHPermanent) {
		t.Fatalf("错误 = %v，期望可识别 ErrSSHPermanent", err)
	}
}

func TestRetrySSHConnectHonorsContextDeadline(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Millisecond)
	defer cancel()
	attempts := 0
	err := retrySSHConnect(ctx, 5*time.Millisecond, nil, func() error {
		attempts++
		return errors.New("dial tcp 203.0.113.10:22: connect: connection refused")
	})
	if err == nil {
		t.Fatal("等待窗口耗尽后返回了 nil")
	}
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("错误 = %v，期望可识别 context.DeadlineExceeded", err)
	}
	if !strings.Contains(err.Error(), "等待 SSH 就绪超时") {
		t.Fatalf("错误文本缺少超时说明：%v", err)
	}
	if attempts < 2 {
		t.Fatalf("尝试次数 = %d，期望多次重试", attempts)
	}
}

func TestRetrySSHConnectStopsOnCancel(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	attempts := 0
	err := retrySSHConnect(ctx, time.Millisecond, nil, func() error {
		attempts++
		return errors.New("connection refused")
	})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("错误 = %v，期望 context.Canceled", err)
	}
	if attempts != 0 {
		t.Fatalf("已取消上下文仍尝试连接 %d 次", attempts)
	}
}

func TestNewSSHClientWithRetryStopsOnPermanentError(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	_, err := NewSSHClientWithRetry(ctx, SSHOptions{Host: "203.0.113.10"}, time.Hour, nil)
	if err == nil {
		t.Fatal("缺少密码时返回了 nil")
	}
	if !errors.Is(err, ErrSSHPermanent) {
		t.Fatalf("错误 = %v，期望可识别 ErrSSHPermanent", err)
	}
}
