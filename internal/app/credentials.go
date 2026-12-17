package app

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/hangone/TempCloudTunnel/internal/cloud"
)

type credentials struct {
	SecretID  string
	SecretKey string
	Token     string
}

type storedCredentials struct {
	SecretID  string `json:"SecretId"`
	SecretKey string `json:"SecretKey"`
	Token     string `json:"Token,omitempty"`
}

const allowProjectCredentialEnv = "TCT_ALLOW_PROJECT_CREDENTIALS"

type credentialCandidate struct {
	Path   string
	Source string
}

func loadCredentials(explicit string) (credentials, error) {
	secretID := strings.TrimSpace(os.Getenv("TENCENTCLOUD_SECRET_ID"))
	secretKey := strings.TrimSpace(os.Getenv("TENCENTCLOUD_SECRET_KEY"))
	token := strings.TrimSpace(os.Getenv("TENCENTCLOUD_SESSION_TOKEN"))
	if token == "" {
		token = strings.TrimSpace(os.Getenv("TENCENTCLOUD_TOKEN"))
	}
	if secretID != "" && secretKey != "" {
		return credentials{SecretID: secretID, SecretKey: secretKey, Token: token}, nil
	}

	candidates, projectFile, err := credentialSearch(explicit)
	if err != nil {
		return credentials{}, err
	}
	for _, candidate := range candidates {
		info, statErr := os.Lstat(candidate.Path)
		if errors.Is(statErr, fs.ErrNotExist) {
			continue
		}
		if statErr != nil {
			return credentials{}, fail("CREDENTIAL_FILE_UNREADABLE", "无法读取腾讯云凭据文件 %s：%v", candidate.Path, statErr)
		}
		if !info.Mode().IsRegular() {
			return credentials{}, fail("CREDENTIAL_FILE_NOT_REGULAR", "腾讯云凭据路径不是普通文件：%s", candidate.Path)
		}
		if runtime.GOOS != "windows" && info.Mode().Perm()&0o077 != 0 {
			return credentials{}, fail(
				"CREDENTIAL_FILE_PERMISSIONS",
				"腾讯云凭据文件 %s 的权限是 %04o，组和其他用户可访问，请运行 chmod 600 %s 修正。",
				candidate.Path,
				info.Mode().Perm(),
				candidate.Path,
			)
		}
		directory := filepath.Dir(candidate.Path)
		if dirInfo, dirErr := os.Stat(directory); dirErr == nil && runtime.GOOS != "windows" && dirInfo.Mode().Perm()&0o077 != 0 {
			return credentials{}, fail(
				"CREDENTIAL_DIR_PERMISSIONS",
				"腾讯云凭据目录 %s 的权限是 %04o，组和其他用户可访问，请运行 chmod 700 %s 修正。",
				directory,
				dirInfo.Mode().Perm(),
				directory,
			)
		}
		content, readErr := os.ReadFile(candidate.Path)
		if readErr != nil {
			return credentials{}, fail("CREDENTIAL_FILE_UNREADABLE", "无法读取腾讯云凭据文件 %s：%v", candidate.Path, readErr)
		}
		var stored storedCredentials
		if err := json.Unmarshal(content, &stored); err != nil {
			return credentials{}, fail("CREDENTIAL_FILE_INVALID", "腾讯云凭据文件不是有效 JSON：%s", candidate.Path)
		}
		stored.SecretID = strings.TrimSpace(stored.SecretID)
		stored.SecretKey = strings.TrimSpace(stored.SecretKey)
		stored.Token = strings.TrimSpace(stored.Token)
		if stored.SecretID == "" || stored.SecretKey == "" {
			return credentials{}, fail("CREDENTIAL_FIELDS_MISSING", "凭据文件需要包含非空的 SecretId 和 SecretKey：%s", candidate.Path)
		}
		return credentials{SecretID: stored.SecretID, SecretKey: stored.SecretKey, Token: stored.Token}, nil
	}

	shown := make([]string, 0, len(candidates))
	for _, candidate := range candidates {
		shown = append(shown, candidate.Path)
	}
	message := "未找到腾讯云凭据。"
	details := map[string]any{
		"environment":               []string{"TENCENTCLOUD_SECRET_ID", "TENCENTCLOUD_SECRET_KEY", "TENCENTCLOUD_SESSION_TOKEN"},
		"searched_files":            shown,
		"allow_project_credentials": projectCredentialsAllowed(),
	}
	if projectFile != "" {
		message = fmt.Sprintf("未找到腾讯云凭据。当前目录存在项目级凭据文件 %s，默认不读取；需要时设置 %s=1。", projectFile, allowProjectCredentialEnv)
		details["project_file"] = projectFile
	}
	return credentials{}, failDetails(
		"CREDENTIALS_MISSING",
		message,
		details,
	)
}

func cloudCredentials(creds credentials) cloud.Credentials {
	return cloud.Credentials{SecretID: creds.SecretID, SecretKey: creds.SecretKey, Token: creds.Token}
}

// credentialSearch 返回按优先级排列的候选凭据文件。当前工作目录下的
// .tct/credentials.json 只有在 TCT_ALLOW_PROJECT_CREDENTIALS=1 时才纳入搜索，
// 否则作为 projectFile 返回，供错误信息提示用户。
func credentialSearch(explicit string) ([]credentialCandidate, string, error) {
	if explicit != "" {
		path, err := expandPath(explicit)
		if err != nil {
			return nil, "", fail("CREDENTIAL_PATH_INVALID", "凭据文件路径无效：%v", err)
		}
		return []credentialCandidate{{Path: path, Source: "explicit"}}, "", nil
	}
	if configured := os.Getenv("TCT_CRED"); configured != "" {
		path, err := expandPath(configured)
		if err != nil {
			return nil, "", fail("CREDENTIAL_PATH_INVALID", "TCT_CRED 路径无效：%v", err)
		}
		return []credentialCandidate{{Path: path, Source: "environment"}}, "", nil
	}

	configRoot := os.Getenv("XDG_CONFIG_HOME")
	if configRoot == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return nil, "", fail("HOME_UNAVAILABLE", "无法确定用户主目录：%v", err)
		}
		configRoot = filepath.Join(home, ".config")
	}
	candidates := []credentialCandidate{
		{Path: filepath.Join(configRoot, "tct", "credentials.json"), Source: "file"},
	}
	cwd, err := os.Getwd()
	if err != nil {
		return candidates, "", nil
	}
	projectPath := filepath.Join(cwd, ".tct", "credentials.json")
	if projectCredentialsAllowed() {
		return append(candidates, credentialCandidate{Path: projectPath, Source: "project"}), "", nil
	}
	if _, statErr := os.Lstat(projectPath); statErr == nil {
		return candidates, projectPath, nil
	}
	return candidates, "", nil
}

func projectCredentialsAllowed() bool {
	switch strings.ToLower(strings.TrimSpace(os.Getenv(allowProjectCredentialEnv))) {
	case "1", "true", "yes", "on":
		return true
	}
	return false
}

// primaryCredentialPath 返回 init 写入凭据的位置。
// 显式路径优先，其次 TCT_CRED，最后是 XDG 配置目录。
func primaryCredentialPath(explicit string) (string, error) {
	if strings.TrimSpace(explicit) != "" {
		path, err := expandPath(explicit)
		if err != nil {
			return "", fail("CREDENTIAL_PATH_INVALID", "凭据文件路径无效：%v", err)
		}
		return path, nil
	}
	if configured := strings.TrimSpace(os.Getenv("TCT_CRED")); configured != "" {
		path, err := expandPath(configured)
		if err != nil {
			return "", fail("CREDENTIAL_PATH_INVALID", "TCT_CRED 路径无效：%v", err)
		}
		return path, nil
	}
	configRoot := strings.TrimSpace(os.Getenv("XDG_CONFIG_HOME"))
	if configRoot == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", fail("HOME_UNAVAILABLE", "无法确定用户主目录：%v", err)
		}
		configRoot = filepath.Join(home, ".config")
	}
	return filepath.Join(configRoot, "tct", "credentials.json"), nil
}

func credentialStatus(explicit string) map[string]any {
	if strings.TrimSpace(os.Getenv("TENCENTCLOUD_SECRET_ID")) != "" &&
		strings.TrimSpace(os.Getenv("TENCENTCLOUD_SECRET_KEY")) != "" {
		return map[string]any{"configured": true, "source": "environment"}
	}
	candidates, projectFile, err := credentialSearch(explicit)
	if err != nil {
		return map[string]any{"configured": false, "source": nil, "error": err.Error()}
	}
	for _, candidate := range candidates {
		info, statErr := os.Lstat(candidate.Path)
		if errors.Is(statErr, fs.ErrNotExist) {
			continue
		}
		if statErr != nil {
			return map[string]any{
				"configured": false,
				"source":     candidate.Source,
				"path":       candidate.Path,
				"error":      statErr.Error(),
			}
		}
		status := map[string]any{
			"configured": false,
			"source":     candidate.Source,
			"path":       candidate.Path,
			"mode":       fmt.Sprintf("%04o", info.Mode().Perm()),
		}
		switch {
		case !info.Mode().IsRegular():
			status["error"] = "凭据路径不是普通文件"
		case runtime.GOOS != "windows" && info.Mode().Perm()&0o077 != 0:
			status["error"] = fmt.Sprintf("凭据文件权限是 %04o，需要 chmod 600", info.Mode().Perm())
		case info.Size() == 0:
			status["error"] = "凭据文件为空"
		default:
			if _, loadErr := loadCredentials(candidate.Path); loadErr != nil {
				status["error"] = loadErr.Error()
			} else {
				status["configured"] = true
			}
		}
		return status
	}
	status := map[string]any{
		"configured":     false,
		"source":         nil,
		"searched_files": candidatePaths(candidates),
	}
	if projectFile != "" {
		status["ignored_project_file"] = projectFile
	}
	return status
}

func candidatePaths(candidates []credentialCandidate) []string {
	paths := make([]string, 0, len(candidates))
	for _, candidate := range candidates {
		paths = append(paths, candidate.Path)
	}
	return paths
}

func expandPath(value string) (string, error) {
	if value == "~" {
		return os.UserHomeDir()
	}
	if strings.HasPrefix(value, "~/") || strings.HasPrefix(value, `~\`) {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", err
		}
		value = filepath.Join(home, value[2:])
	}
	absolute, err := filepath.Abs(value)
	if err != nil {
		return "", fmt.Errorf("absolute path: %w", err)
	}
	return absolute, nil
}
