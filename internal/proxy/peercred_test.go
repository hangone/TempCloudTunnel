package proxy

import (
	"net"
	"os"
	"testing"
)

func TestVerifyPeerUserAllowsPipe(t *testing.T) {
	client, server := net.Pipe()
	defer client.Close()
	defer server.Close()
	if err := verifyPeerUser(server); err != nil {
		t.Fatalf("net.Pipe 对端校验返回 %v，期望 nil", err)
	}
}

func TestVerifyPeerUserAllowsLocalProcess(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	client, err := net.Dial("tcp", listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	server, err := listener.Accept()
	if err != nil {
		t.Fatal(err)
	}
	defer server.Close()
	if err := verifyPeerUser(server); err != nil {
		t.Fatalf("本机进程连接校验返回 %v，期望 nil", err)
	}
}

func TestVerifyPeerUIDRejectsOtherUser(t *testing.T) {
	if err := verifyPeerUID(os.Getuid()); err != nil {
		t.Fatalf("当前 UID 校验返回 %v，期望 nil", err)
	}
	if err := verifyPeerUID(os.Getuid() + 1); err == nil {
		t.Fatal("其它 UID 通过了校验")
	}
}
