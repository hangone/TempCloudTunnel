package proxy

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/pem"
	"os"
	"path/filepath"
	"testing"

	"golang.org/x/crypto/ssh"
)

func TestDirectTCPIPRequestEncoding(t *testing.T) {
	payload := ssh.Marshal(newDirectTCPIPPayload("example.com", 443))
	expected := []byte{
		0, 0, 0, 11, 'e', 'x', 'a', 'm', 'p', 'l', 'e', '.', 'c', 'o', 'm',
		0, 0, 1, 187,
		0, 0, 0, 7, '0', '.', '0', '.', '0', '.', '0',
		0, 0, 0, 0,
	}
	if !bytes.Equal(payload, expected) {
		t.Fatalf("direct-tcpip 请求 = %v", payload)
	}
}

func TestPortNumber(t *testing.T) {
	tests := map[string]uint32{
		"443":   443,
		"0":     0,
		"65536": 0,
		"abc":   0,
	}
	for value, expected := range tests {
		if result := portNumber(value); result != expected {
			t.Fatalf("%s = %d，期望 %d", value, result, expected)
		}
	}
}

func TestHostKeyCallbackFirstUseAndMismatch(t *testing.T) {
	keyPath := filepath.Join(t.TempDir(), "host_key")
	writeTestKey(t, keyPath)
	key := readTestKey(t, keyPath)
	otherPath := filepath.Join(t.TempDir(), "other_key")
	writeTestKey(t, otherPath)
	otherKey := readTestKey(t, otherPath)
	knownHosts := filepath.Join(t.TempDir(), "known_hosts")
	options := SSHOptions{
		KnownHostsFile:   knownHosts,
		AcceptNewHostKey: true,
	}
	callback, err := hostKeyCallback(options)
	if err != nil {
		t.Fatal(err)
	}
	remote := &testAddr{value: "192.0.2.10:22"}
	if err := callback("192.0.2.10:22", remote, key.PublicKey()); err != nil {
		t.Fatal(err)
	}
	content, err := os.ReadFile(knownHosts)
	if err != nil {
		t.Fatal(err)
	}
	if len(bytes.Split(bytes.TrimSpace(content), []byte("\n"))) != 1 {
		t.Fatal("重复记录主机键")
	}
	if err := callback("192.0.2.10:22", remote, key.PublicKey()); err != nil {
		t.Fatal(err)
	}
	if err := callback("192.0.2.10:22", remote, otherKey.PublicKey()); err == nil {
		t.Fatal("主机键变化未被拒绝")
	}
	fingerprint, err := HostKeyFingerprint(knownHosts, "192.0.2.10", 22)
	if err != nil {
		t.Fatal(err)
	}
	if fingerprint == "" {
		t.Fatal("没有读取主机键指纹")
	}
	info, err := os.Stat(knownHosts)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("known_hosts 权限 = %o", info.Mode().Perm())
	}
}

func TestHostKeyCallbackRejectsUnknown(t *testing.T) {
	keyPath := filepath.Join(t.TempDir(), "host_key")
	writeTestKey(t, keyPath)
	key := readTestKey(t, keyPath)
	callback, err := hostKeyCallback(SSHOptions{
		KnownHostsFile: filepath.Join(t.TempDir(), "known_hosts"),
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := callback("192.0.2.10:22", &testAddr{value: "192.0.2.10:22"}, key.PublicKey()); err == nil {
		t.Fatal("未记录的主机键未被拒绝")
	}
}

type testAddr struct {
	value string
}

func (address *testAddr) Network() string {
	return "tcp"
}

func (address *testAddr) String() string {
	return address.value
}

func writeTestKey(t *testing.T, path string) {
	t.Helper()
	_, privateKey, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	block, err := ssh.MarshalPrivateKey(privateKey, "")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, pem.EncodeToMemory(block), 0o600); err != nil {
		t.Fatal(err)
	}
}

func readTestKey(t *testing.T, path string) ssh.Signer {
	t.Helper()
	content, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	key, err := ssh.ParsePrivateKey(content)
	if err != nil {
		t.Fatal(err)
	}
	return key
}
