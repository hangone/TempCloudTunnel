package app

import (
	"bytes"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/hangone/TempCloudTunnel/internal/config"
)

// isolateCredentials 清空所有凭据来源，让测试只看到自己创建的文件。
func isolateCredentials(t *testing.T) string {
	t.Helper()
	t.Setenv("TENCENTCLOUD_SECRET_ID", "")
	t.Setenv("TENCENTCLOUD_SECRET_KEY", "")
	t.Setenv("TENCENTCLOUD_SESSION_TOKEN", "")
	t.Setenv("TENCENTCLOUD_TOKEN", "")
	t.Setenv("TCT_CRED", "")
	t.Setenv(allowProjectCredentialEnv, "")
	root := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(root, "xdg"))
	return root
}

func writeCredentialFile(t *testing.T, path string, mode os.FileMode) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatalf("创建目录失败：%v", err)
	}
	content := []byte(`{"SecretId":"AKIDtest","SecretKey":"secret"}`)
	if err := os.WriteFile(path, content, mode); err != nil {
		t.Fatalf("写入凭据失败：%v", err)
	}
	if err := os.Chmod(path, mode); err != nil {
		t.Fatalf("设置权限失败：%v", err)
	}
}

func TestLoadCredentialsAcceptsPrivateFile(t *testing.T) {
	root := isolateCredentials(t)
	path := filepath.Join(root, "credentials.json")
	writeCredentialFile(t, path, 0o600)
	creds, err := loadCredentials(path)
	if err != nil {
		t.Fatalf("加载凭据失败：%v", err)
	}
	if creds.SecretID != "AKIDtest" || creds.SecretKey != "secret" {
		t.Fatalf("凭据内容 = %+v", creds)
	}
}

func TestLoadCredentialsReadsTokenFromFileAndEnvironment(t *testing.T) {
	root := isolateCredentials(t)
	path := filepath.Join(root, "credentials.json")
	if err := os.WriteFile(path, []byte(`{"SecretId":"id-file","SecretKey":"key-file","Token":"token-file"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, 0o600); err != nil {
		t.Fatal(err)
	}
	creds, err := loadCredentials(path)
	if err != nil {
		t.Fatalf("加载文件凭据失败：%v", err)
	}
	if creds.Token != "token-file" {
		t.Fatalf("文件 Token = %q", creds.Token)
	}

	t.Setenv("TENCENTCLOUD_SECRET_ID", "id-env")
	t.Setenv("TENCENTCLOUD_SECRET_KEY", "key-env")
	t.Setenv("TENCENTCLOUD_SESSION_TOKEN", "token-env")
	creds, err = loadCredentials(path)
	if err != nil {
		t.Fatalf("加载环境凭据失败：%v", err)
	}
	if creds.SecretID != "id-env" || creds.Token != "token-env" {
		t.Fatalf("环境凭据 = %+v", creds)
	}

	t.Setenv("TENCENTCLOUD_SESSION_TOKEN", "")
	t.Setenv("TENCENTCLOUD_TOKEN", "token-alias")
	creds, err = loadCredentials(path)
	if err != nil {
		t.Fatalf("加载别名 Token 失败：%v", err)
	}
	if creds.Token != "token-alias" {
		t.Fatalf("别名 Token = %q", creds.Token)
	}
}

func TestInitWritesTokenToCredentialFile(t *testing.T) {
	root := isolateCredentials(t)
	credentialPath := filepath.Join(root, "credentials.json")
	t.Setenv("TCT_CONFIG", filepath.Join(root, "config", "config.json"))
	t.Setenv("TCT_CRED", credentialPath)
	command := commandContext{
		Command: "init",
		Options: commandOptions{
			InitSecretID:    "id-token",
			InitSecretKey:   "key-token",
			InitToken:       "token-init",
			InitSkipVerify:  true,
			InitNonInteract: true,
		},
		Paths: mustResolveTestPaths(t),
	}
	if _, err := command.init(); err != nil {
		t.Fatalf("init 失败：%v", err)
	}
	creds, err := loadCredentials(credentialPath)
	if err != nil {
		t.Fatalf("读取写入的凭据失败：%v", err)
	}
	if creds.SecretID != "id-token" || creds.SecretKey != "key-token" || creds.Token != "token-init" {
		t.Fatalf("写入凭据 = %+v", creds)
	}
}

func TestLoadCredentialsRejectsLoosePermissions(t *testing.T) {
	root := isolateCredentials(t)
	path := filepath.Join(root, "credentials.json")
	writeCredentialFile(t, path, 0o644)
	_, err := loadCredentials(path)
	requireAppCode(t, err, "CREDENTIAL_FILE_PERMISSIONS")
}

func TestLoadCredentialsRejectsLooseDirectoryPermissions(t *testing.T) {
	root := isolateCredentials(t)
	shared := filepath.Join(root, "shared")
	if err := os.MkdirAll(shared, 0o700); err != nil {
		t.Fatalf("创建目录失败：%v", err)
	}
	if err := os.Chmod(shared, 0o755); err != nil {
		t.Fatalf("设置目录权限失败：%v", err)
	}
	path := filepath.Join(shared, "credentials.json")
	writeCredentialFile(t, path, 0o600)
	_, err := loadCredentials(path)
	requireAppCode(t, err, "CREDENTIAL_DIR_PERMISSIONS")
}

func TestLoadCredentialsRejectsSymlink(t *testing.T) {
	root := isolateCredentials(t)
	target := filepath.Join(root, "target.json")
	writeCredentialFile(t, target, 0o600)
	link := filepath.Join(root, "credentials.json")
	if err := os.Symlink(target, link); err != nil {
		t.Skipf("当前平台无法创建符号链接：%v", err)
	}
	_, err := loadCredentials(link)
	requireAppCode(t, err, "CREDENTIAL_FILE_NOT_REGULAR")
}

func TestLoadCredentialsRejectsDirectory(t *testing.T) {
	root := isolateCredentials(t)
	path := filepath.Join(root, "credentials.json")
	if err := os.MkdirAll(path, 0o700); err != nil {
		t.Fatalf("创建目录失败：%v", err)
	}
	_, err := loadCredentials(path)
	requireAppCode(t, err, "CREDENTIAL_FILE_NOT_REGULAR")
}

func TestLoadCredentialsIgnoresProjectFileByDefault(t *testing.T) {
	isolateCredentials(t)
	workdir := t.TempDir()
	writeCredentialFile(t, filepath.Join(workdir, ".tct", "credentials.json"), 0o600)
	t.Chdir(workdir)

	_, err := loadCredentials("")
	requireAppCode(t, err, "CREDENTIALS_MISSING")
	var appErr *Error
	if !errors.As(err, &appErr) {
		t.Fatalf("错误类型 = %T", err)
	}
	details, ok := appErr.Details.(map[string]any)
	if !ok {
		t.Fatalf("details 类型 = %T", appErr.Details)
	}
	if details["project_file"] == "" || details["project_file"] == nil {
		t.Fatalf("错误未提示被忽略的项目级凭据文件：%#v", details)
	}
}

func TestLoadCredentialsUsesProjectFileWhenAllowed(t *testing.T) {
	isolateCredentials(t)
	workdir := t.TempDir()
	writeCredentialFile(t, filepath.Join(workdir, ".tct", "credentials.json"), 0o600)
	t.Chdir(workdir)
	t.Setenv(allowProjectCredentialEnv, "1")

	creds, err := loadCredentials("")
	if err != nil {
		t.Fatalf("允许后加载项目凭据失败：%v", err)
	}
	if creds.SecretID != "AKIDtest" {
		t.Fatalf("SecretId = %q", creds.SecretID)
	}
}

func TestCredentialStatusMarksProjectSource(t *testing.T) {
	isolateCredentials(t)
	workdir := t.TempDir()
	writeCredentialFile(t, filepath.Join(workdir, ".tct", "credentials.json"), 0o600)
	t.Chdir(workdir)
	t.Setenv(allowProjectCredentialEnv, "1")

	status := credentialStatus("")
	if status["source"] != "project" {
		t.Fatalf("source = %v，期望 project", status["source"])
	}
	if status["configured"] != true {
		t.Fatalf("configured = %v", status["configured"])
	}
}

func TestCredentialStatusReportsIgnoredProjectFile(t *testing.T) {
	isolateCredentials(t)
	workdir := t.TempDir()
	projectPath := filepath.Join(workdir, ".tct", "credentials.json")
	writeCredentialFile(t, projectPath, 0o600)
	t.Chdir(workdir)

	status := credentialStatus("")
	if status["configured"] != false {
		t.Fatalf("configured = %v，期望 false", status["configured"])
	}
	if status["ignored_project_file"] != projectPath {
		t.Fatalf("ignored_project_file = %v，期望 %s", status["ignored_project_file"], projectPath)
	}
}

func TestCredentialStatusRejectsLoosePermissions(t *testing.T) {
	root := isolateCredentials(t)
	path := filepath.Join(root, "credentials.json")
	writeCredentialFile(t, path, 0o644)

	status := credentialStatus(path)
	if status["configured"] != false {
		t.Fatalf("权限过宽的凭据被报告为已配置：%#v", status)
	}
	if message, _ := status["error"].(string); !strings.Contains(message, "chmod 600") {
		t.Fatalf("凭据权限错误 = %#v", status["error"])
	}
}

func TestCredentialStatusRejectsInvalidJSON(t *testing.T) {
	root := isolateCredentials(t)
	path := filepath.Join(root, "credentials.json")
	if err := os.WriteFile(path, []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}

	status := credentialStatus(path)
	if status["configured"] != false {
		t.Fatalf("无效 JSON 被报告为已配置：%#v", status)
	}
	if message, _ := status["error"].(string); message == "" {
		t.Fatalf("无效凭据缺少错误说明：%#v", status)
	}
}

func TestConfigErrorCarriesHint(t *testing.T) {
	cases := []*config.Error{
		{Code: "CONFIG_KEY_UNKNOWN", Message: "未知配置键：price。"},
		{Code: "CONFIG_VALUE_INVALID", Message: "output 取值非法。"},
		{Code: "CONFIG_FILE_PERMISSIONS", Message: "权限过宽。"},
		{Code: "CONFIG_JSON_INVALID", Message: "JSON 无效。"},
	}
	for _, source := range cases {
		t.Run(source.Code, func(t *testing.T) {
			converted, ok := configError(source).(*Error)
			if !ok {
				t.Fatalf("configError 返回类型错误")
			}
			if converted.Code != source.Code {
				t.Fatalf("Code = %s，期望 %s", converted.Code, source.Code)
			}
			if converted.Hint == "" {
				t.Fatalf("错误码 %s 缺少 hint", source.Code)
			}
			if converted.Hint != hintForCode(source.Code) {
				t.Fatalf("Hint = %q，期望 %q", converted.Hint, hintForCode(source.Code))
			}
		})
	}
}

func TestInitRejectsExistingCredentialDirectoryWithLoosePermissions(t *testing.T) {
	root := isolateCredentials(t)
	shared := filepath.Join(root, "shared")
	if err := os.MkdirAll(shared, 0o755); err != nil {
		t.Fatalf("创建共享目录失败：%v", err)
	}
	if err := os.Chmod(shared, 0o755); err != nil {
		t.Fatalf("设置共享目录权限失败：%v", err)
	}
	credentialPath := filepath.Join(shared, "credentials.json")
	t.Setenv("TCT_CONFIG", filepath.Join(root, "config", "config.json"))
	t.Setenv("TCT_CRED", credentialPath)

	var stdout, stderr bytes.Buffer
	code := Run([]string{"init", "--non-interactive", "--skip-verify", "--secret-id", "AKIDtest", "--secret-key", "secret"}, &stdout, &stderr)
	if code != 1 {
		t.Fatalf("tct init 退出码 = %d，stdout = %s，stderr = %s", code, stdout.String(), stderr.String())
	}
	if !strings.Contains(stdout.String(), "CREDENTIAL_DIR_PERMISSIONS_FAILED") {
		t.Fatalf("tct init 错误码不符：stdout = %s", stdout.String())
	}
	assertPermission(t, shared, 0o755)
	if _, err := os.Stat(credentialPath); !os.IsNotExist(err) {
		t.Fatalf("凭据文件已创建：%v", err)
	}
}

func TestInitTightensNewCredentialDirectory(t *testing.T) {
	root := isolateCredentials(t)
	credentialPath := filepath.Join(root, "fresh", "credentials.json")
	t.Setenv("TCT_CONFIG", filepath.Join(root, "config", "config.json"))
	t.Setenv("TCT_CRED", credentialPath)

	code := Run([]string{"init", "--non-interactive", "--skip-verify", "--secret-id", "AKIDtest", "--secret-key", "secret"}, io.Discard, io.Discard)
	if code != 0 {
		t.Fatalf("tct init 退出码 = %d", code)
	}
	assertPermission(t, filepath.Dir(credentialPath), 0o700)
	assertPermission(t, credentialPath, 0o600)
}

func requireAppCode(t *testing.T, err error, code string) {
	t.Helper()
	if err == nil {
		t.Fatalf("期望错误码 %s，实际没有错误", code)
	}
	var appErr *Error
	if !errors.As(err, &appErr) {
		t.Fatalf("错误类型 = %T，期望 *Error", err)
	}
	if appErr.Code != code {
		t.Fatalf("错误码 = %s，期望 %s，消息：%s", appErr.Code, code, appErr.Message)
	}
}
