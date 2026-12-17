package app

import (
	"errors"
	"strings"
	"testing"

	"github.com/hangone/TempCloudTunnel/internal/cloud"
)

func testReadyCandidates() []cloud.Candidate {
	return []cloud.Candidate{{
		Region: "ap-guangzhou", Zone: "ap-guangzhou-3", InstanceType: "S5.MEDIUM4",
		ImageID: "img-test", Arch: "x86_64",
	}}
}

func TestUpPreservesInstanceWhenWaitForIPFails(t *testing.T) {
	filePaths := mustResolveTestPaths(t)
	resource := &fakeResource{waitReadyErr: errors.New("等待公网 IP 超时")}
	command := commandContext{Options: defaultOptions(), Paths: filePaths, Resource: resource}
	command.Options.NoProxy = true
	command.Options.SSHSource = "203.0.113.10"
	_, err := command.upWithCandidates(testReadyCandidates())
	appErr, ok := err.(*Error)
	if !ok || appErr.Code != "INSTANCE_READY_FAILED" {
		t.Fatalf("错误 = %#v，期望 INSTANCE_READY_FAILED", err)
	}
	details, _ := appErr.Details.(map[string]any)
	if details["instance_preserved"] != true || details["instance_id"] != "ins-test" {
		t.Fatalf("错误详情 = %#v", appErr.Details)
	}
	if resource.terminateCalls != 0 {
		t.Fatalf("实例等待就绪失败后仍终止了 %d 次", resource.terminateCalls)
	}
	if len(resource.groupsDeleted) != 0 {
		t.Fatalf("实例等待就绪失败后删除了安全组：%#v", resource.groupsDeleted)
	}
	state, loadErr := loadMachineState(filePaths.StateFile)
	if loadErr != nil {
		t.Fatal(loadErr)
	}
	if state == nil || state.InstanceID != "ins-test" {
		t.Fatalf("保留的实例状态 = %#v", state)
	}
	if !strings.Contains(appErr.Hint, "tct restart") {
		t.Fatalf("错误提示缺少重试命令：%s", appErr.Hint)
	}
}

func TestUpPreservesInstanceWhenProxyFails(t *testing.T) {
	filePaths := mustResolveTestPaths(t)
	resource := &fakeResource{}
	var captured launchOptions
	command := commandContext{
		Options:  defaultOptions(),
		Paths:    filePaths,
		Resource: resource,
		launchProxyHook: func(options launchOptions) (proxyState, error) {
			captured = options
			return proxyState{}, failDetails("PROXY_START_FAILED", "代理进程报告启动失败。", map[string]any{
				"log": options.Paths.ProxyLog,
			})
		},
	}
	command.Options.SSHSource = "203.0.113.10"
	_, err := command.upWithCandidates(testReadyCandidates())
	appErr, ok := err.(*Error)
	if !ok || appErr.Code != "PROXY_START_FAILED" {
		t.Fatalf("错误 = %#v，期望 PROXY_START_FAILED", err)
	}
	if captured.WaitTimeout <= 0 || captured.WaitTimeout > defaultWaitTimeout {
		t.Fatalf("传递的等待超时 = %s，期望在 0 到 %s 之间", captured.WaitTimeout, defaultWaitTimeout)
	}
	details, _ := appErr.Details.(map[string]any)
	if details["instance_preserved"] != true || details["instance"] == nil {
		t.Fatalf("错误详情 = %#v", appErr.Details)
	}
	if details["log"] != filePaths.ProxyLog {
		t.Fatalf("原始代理详情被丢弃：%#v", appErr.Details)
	}
	if resource.terminateCalls != 0 {
		t.Fatalf("代理启动失败后仍终止了 %d 次实例", resource.terminateCalls)
	}
	if len(resource.groupsDeleted) != 0 {
		t.Fatalf("代理启动失败后删除了安全组：%#v", resource.groupsDeleted)
	}
	state, loadErr := loadMachineState(filePaths.StateFile)
	if loadErr != nil {
		t.Fatal(loadErr)
	}
	if state == nil || state.InstanceID != "ins-test" {
		t.Fatalf("保留的实例状态 = %#v", state)
	}
	if !strings.Contains(appErr.Hint, "tct restart") {
		t.Fatalf("错误提示缺少重试命令：%s", appErr.Hint)
	}
}
