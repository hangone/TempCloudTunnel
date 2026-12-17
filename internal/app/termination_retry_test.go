package app

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/hangone/TempCloudTunnel/internal/cloud"
)

func TestTerminateInstanceWithRetryRetriesPending(t *testing.T) {
	previous := terminationRetryInterval
	terminationRetryInterval = time.Millisecond
	t.Cleanup(func() { terminationRetryInterval = previous })

	resource := &fakeResource{
		terminateErrs: []error{cloud.ErrInstanceTerminationPending, cloud.ErrInstanceTerminationPending},
	}
	if err := terminateInstanceWithRetry(context.Background(), resource, "ap-guangzhou", "ins-pending"); err != nil {
		t.Fatalf("终止重试返回错误：%v", err)
	}
	if resource.terminateCalls != 3 {
		t.Fatalf("终止调用次数 = %d，期望 3", resource.terminateCalls)
	}
}

func TestTerminateInstanceWithRetryStopsOnPermanentError(t *testing.T) {
	previous := terminationRetryInterval
	terminationRetryInterval = time.Millisecond
	t.Cleanup(func() { terminationRetryInterval = previous })

	resource := &fakeResource{terminateErr: errors.New("权限不足")}
	if err := terminateInstanceWithRetry(context.Background(), resource, "ap-guangzhou", "ins-permanent"); err == nil {
		t.Fatal("永久错误返回 nil")
	}
	if resource.terminateCalls != 1 {
		t.Fatalf("终止调用次数 = %d，期望 1", resource.terminateCalls)
	}
}

func TestTerminateInstanceWithRetryStopsOnContextCancel(t *testing.T) {
	previous := terminationRetryInterval
	terminationRetryInterval = 5 * time.Millisecond
	t.Cleanup(func() { terminationRetryInterval = previous })

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
	defer cancel()
	resource := &fakeResource{terminateErr: cloud.ErrInstanceTerminationPending}
	err := terminateInstanceWithRetry(ctx, resource, "ap-guangzhou", "ins-pending")
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("上下文取消错误 = %v", err)
	}
	if resource.terminateCalls == 0 {
		t.Fatal("终止一次都未调用")
	}
}

func TestTerminateCommandAndDownRetryPendingInstance(t *testing.T) {
	previous := terminationRetryInterval
	terminationRetryInterval = time.Millisecond
	t.Cleanup(func() { terminationRetryInterval = previous })

	filePaths := mustResolveTestPaths(t)
	resource := &fakeResource{
		described: []*cloud.RemoteInstance{{ID: "ins-pending", State: "RUNNING", ManagedBy: "tct"}},
		terminateErrs: []error{
			cloud.ErrInstanceTerminationPending,
			cloud.ErrInstanceTerminationPending,
		},
	}
	command := commandContext{
		Options: commandOptions{
			Region:     "ap-guangzhou",
			InstanceID: "ins-pending",
			Confirm:    true,
		},
		Paths:    filePaths,
		Resource: resource,
	}
	if _, err := command.terminate(); err != nil {
		t.Fatalf("terminate 命令返回错误：%v", err)
	}
	if resource.terminateCalls != 3 {
		t.Fatalf("terminate 调用次数 = %d，期望 3", resource.terminateCalls)
	}

	state := &machineState{
		InstanceID:         "ins-pending",
		Region:             "ap-guangzhou",
		SecurityGroup:      "sg-test",
		SecurityGroupOwned: true,
	}
	resource.terminateErrs = []error{cloud.ErrInstanceTerminationPending}
	resource.terminateCalls = 0
	if err := command.deleteInstanceAndGroup(context.Background(), state); err != nil {
		t.Fatalf("deleteInstanceAndGroup 返回错误：%v", err)
	}
	if resource.terminateCalls != 2 || len(resource.groupsDeleted) != 1 {
		t.Fatalf("清理调用 = terminate %d 次，删除安全组 %v", resource.terminateCalls, resource.groupsDeleted)
	}
}
