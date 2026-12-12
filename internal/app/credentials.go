package app

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

type credentials struct {
	SecretID  string
	SecretKey string
}

type storedCredentials struct {
	SecretID  string `json:"SecretId"`
	SecretKey string `json:"SecretKey"`
}

func loadCredentials(explicit string) (credentials, error) {
	secretID := strings.TrimSpace(os.Getenv("TENCENTCLOUD_SECRET_ID"))
	secretKey := strings.TrimSpace(os.Getenv("TENCENTCLOUD_SECRET_KEY"))
	if secretID != "" && secretKey != "" {
		return credentials{SecretID: secretID, SecretKey: secretKey}, nil
	}

	candidates, err := credentialCandidates(explicit)
	if err != nil {
		return credentials{}, err
	}
	for _, candidate := range candidates {
		content, readErr := os.ReadFile(candidate)
		if os.IsNotExist(readErr) {
			continue
		}
		if readErr != nil {
			return credentials{}, fail("CREDENTIAL_FILE_UNREADABLE", "无法读取腾讯云凭据文件 %s：%v", candidate, readErr)
		}
		var stored storedCredentials
		if err := json.Unmarshal(content, &stored); err != nil {
			return credentials{}, fail("CREDENTIAL_FILE_INVALID", "腾讯云凭据文件不是有效 JSON：%s", candidate)
		}
		stored.SecretID = strings.TrimSpace(stored.SecretID)
		stored.SecretKey = strings.TrimSpace(stored.SecretKey)
		if stored.SecretID == "" || stored.SecretKey == "" {
			return credentials{}, fail("CREDENTIAL_FIELDS_MISSING", "凭据文件需要包含非空的 SecretId 和 SecretKey：%s", candidate)
		}
		return credentials{SecretID: stored.SecretID, SecretKey: stored.SecretKey}, nil
	}

	shown := make([]string, 0, len(candidates))
	for _, candidate := range candidates {
		shown = append(shown, candidate)
	}
	return credentials{}, failDetails(
		"CREDENTIALS_MISSING",
		"未找到腾讯云凭据。",
		map[string]any{
			"environment":    []string{"TENCENTCLOUD_SECRET_ID", "TENCENTCLOUD_SECRET_KEY"},
			"searched_files": shown,
		},
	)
}

func credentialCandidates(explicit string) ([]string, error) {
	if explicit != "" {
		path, err := expandPath(explicit)
		if err != nil {
			return nil, fail("CREDENTIAL_PATH_INVALID", "凭据文件路径无效：%v", err)
		}
		return []string{path}, nil
	}
	if configured := os.Getenv("TCT_CRED"); configured != "" {
		path, err := expandPath(configured)
		if err != nil {
			return nil, fail("CREDENTIAL_PATH_INVALID", "TCT_CRED 路径无效：%v", err)
		}
		return []string{path}, nil
	}

	configRoot := os.Getenv("XDG_CONFIG_HOME")
	if configRoot == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return nil, fail("HOME_UNAVAILABLE", "无法确定用户主目录：%v", err)
		}
		configRoot = filepath.Join(home, ".config")
	}
	cwd, err := os.Getwd()
	if err != nil {
		return nil, fail("WORKDIR_UNAVAILABLE", "无法确定当前目录：%v", err)
	}
	return []string{
		filepath.Join(configRoot, "tct", "credentials.json"),
		filepath.Join(cwd, ".tct", "credentials.json"),
	}, nil
}

func credentialStatus(explicit string) map[string]any {
	if strings.TrimSpace(os.Getenv("TENCENTCLOUD_SECRET_ID")) != "" &&
		strings.TrimSpace(os.Getenv("TENCENTCLOUD_SECRET_KEY")) != "" {
		return map[string]any{"configured": true, "source": "environment"}
	}
	candidates, err := credentialCandidates(explicit)
	if err != nil {
		return map[string]any{"configured": false, "source": nil, "error": err.Error()}
	}
	for _, candidate := range candidates {
		info, statErr := os.Stat(candidate)
		if statErr == nil && info.Mode().IsRegular() {
			return map[string]any{
				"configured": info.Size() > 0,
				"source":     "file",
				"path":       candidate,
			}
		}
	}
	return map[string]any{
		"configured":     false,
		"source":         nil,
		"searched_files": candidates,
	}
}

func expandPath(value string) (string, error) {
	if value == "~" {
		return os.UserHomeDir()
	}
	if strings.HasPrefix(value, "~/") {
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
