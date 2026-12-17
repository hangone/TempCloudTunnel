//go:build linux

package proxy

import (
	"testing"

	"golang.org/x/sys/unix"
)

func TestUcredUID(t *testing.T) {
	uid, supported := ucredUID(&unix.Ucred{Uid: 1000})
	if !supported || uid != 1000 {
		t.Fatalf("有效 UID 解析 = %d / %v，期望 1000 / true", uid, supported)
	}
	uid, supported = ucredUID(&unix.Ucred{Uid: ^uint32(0)})
	if supported || uid != 0 {
		t.Fatalf("缺失凭据解析 = %d / %v，期望 0 / false", uid, supported)
	}
	uid, supported = ucredUID(nil)
	if supported || uid != 0 {
		t.Fatalf("空凭据解析 = %d / %v，期望 0 / false", uid, supported)
	}
}
