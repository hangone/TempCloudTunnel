package app

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestEmbeddedSkillMatchesTopLevelFile(t *testing.T) {
	content, err := os.ReadFile(filepath.Join("..", "..", "skills", "tct", "SKILL.md"))
	if err != nil {
		t.Fatalf("读取顶层 Skill 失败：%v", err)
	}
	if string(content) != embeddedSkill {
		t.Fatal("terminal app 嵌入的 Skill 与 skills/tct/SKILL.md 不一致")
	}
	if !strings.HasPrefix(embeddedSkill, "---\nname: tct\n") {
		t.Fatalf("Skill frontmatter 无效：%s", embeddedSkill[:80])
	}
}

func TestSkillShowAndPath(t *testing.T) {
	var stdout, stderr bytes.Buffer
	if code := Run([]string{"skill", "show"}, &stdout, &stderr); code != 0 {
		t.Fatalf("skill show 退出码 = %d，stderr = %s", code, stderr.String())
	}
	if !strings.Contains(stdout.String(), "name: tct") {
		t.Fatalf("skill show 输出缺少 frontmatter：%s", stdout.String())
	}

	root := t.TempDir()
	t.Setenv("HOME", root)
	stdout.Reset()
	if code := Run([]string{"skill", "path", "--client", "codex", "--text"}, &stdout, &stderr); code != 0 {
		t.Fatalf("skill path 退出码 = %d，stderr = %s", code, stderr.String())
	}
	want := filepath.Join(root, ".codex", "skills", "tct", "SKILL.md")
	if !strings.Contains(stdout.String(), want) {
		t.Fatalf("skill path 输出 = %s，期望包含 %s", stdout.String(), want)
	}
}

func TestSkillPathClients(t *testing.T) {
	root := t.TempDir()
	t.Setenv("HOME", root)
	working := t.TempDir()
	original, err := os.Getwd()
	if err != nil {
		t.Fatalf("读取工作目录失败：%v", err)
	}
	if err := os.Chdir(working); err != nil {
		t.Fatalf("切换工作目录失败：%v", err)
	}
	t.Cleanup(func() { _ = os.Chdir(original) })
	working, err = os.Getwd()
	if err != nil {
		t.Fatalf("读取切换后的工作目录失败：%v", err)
	}

	cases := []struct {
		client string
		path   string
	}{
		{"codex", filepath.Join(root, ".codex", "skills", "tct", "SKILL.md")},
		{"claude", filepath.Join(root, ".claude", "skills", "tct", "SKILL.md")},
		{"agents", filepath.Join(working, ".agents", "skills", "tct", "SKILL.md")},
	}
	for _, test := range cases {
		options := commandOptions{SkillClient: test.client}
		path, appErr := skillInstallPath(options)
		if appErr != nil {
			t.Fatalf("%s 路径失败：%v", test.client, appErr)
		}
		if path != test.path {
			t.Fatalf("%s 路径 = %s，期望 %s", test.client, path, test.path)
		}
	}
}

func TestSkillInstallRefusesOverwriteAndForceUpdates(t *testing.T) {
	root := t.TempDir()
	t.Setenv("HOME", root)
	var stdout, stderr bytes.Buffer
	if code := Run([]string{"skill", "install", "--client", "codex", "--text"}, &stdout, &stderr); code != 0 {
		t.Fatalf("首次安装退出码 = %d，stderr = %s", code, stderr.String())
	}
	path := filepath.Join(root, ".codex", "skills", "tct", "SKILL.md")
	info, err := os.Stat(path)
	if err != nil {
		t.Fatalf("Skill 文件不存在：%v", err)
	}
	if info.Mode().Perm() != 0o644 {
		t.Fatalf("Skill 文件权限 = %04o，期望 0644", info.Mode().Perm())
	}

	stdout.Reset()
	if code := Run([]string{"skill", "install", "--client", "codex", "--text"}, &stdout, &stderr); code != 1 {
		t.Fatalf("重复安装退出码 = %d，stdout = %s", code, stdout.String())
	}
	if !strings.Contains(stdout.String(), "错误码：SKILL_FILE_EXISTS") {
		t.Fatalf("重复安装错误 = %s", stdout.String())
	}

	stdout.Reset()
	if code := Run([]string{"skill", "install", "--client", "codex", "--force", "--text"}, &stdout, &stderr); code != 0 {
		t.Fatalf("--force 安装退出码 = %d，stdout = %s", code, stdout.String())
	}
	if !strings.Contains(stdout.String(), "Skill 已更新") {
		t.Fatalf("--force 输出 = %s", stdout.String())
	}
}

func TestSkillInstallToCustomDirectory(t *testing.T) {
	directory := filepath.Join(t.TempDir(), "custom-skill")
	var stdout, stderr bytes.Buffer
	if code := Run([]string{"skill", "install", "--dest", directory, "--text"}, &stdout, &stderr); code != 0 {
		t.Fatalf("自定义目录安装退出码 = %d，stdout = %s", code, stdout.String())
	}
	path := filepath.Join(directory, "SKILL.md")
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("自定义目录缺少 SKILL.md：%v", err)
	}
}

func TestSkillInstallProject(t *testing.T) {
	working := t.TempDir()
	original, err := os.Getwd()
	if err != nil {
		t.Fatalf("读取工作目录失败：%v", err)
	}
	if err := os.Chdir(working); err != nil {
		t.Fatalf("切换工作目录失败：%v", err)
	}
	t.Cleanup(func() { _ = os.Chdir(original) })
	working, err = os.Getwd()
	if err != nil {
		t.Fatalf("读取切换后的工作目录失败：%v", err)
	}

	var stdout, stderr bytes.Buffer
	if code := Run([]string{"skill", "install", "--project", "--text"}, &stdout, &stderr); code != 0 {
		t.Fatalf("项目安装退出码 = %d，stdout = %s", code, stdout.String())
	}
	path := filepath.Join(working, ".agents", "skills", "tct", "SKILL.md")
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("项目 Skill 文件不存在：%v", err)
	}

	stdout.Reset()
	if code := Run([]string{"skill", "path", "--project", "--text"}, &stdout, &stderr); code != 0 {
		t.Fatalf("项目路径退出码 = %d，stdout = %s", code, stdout.String())
	}
	if !strings.Contains(stdout.String(), path) {
		t.Fatalf("项目路径输出 = %s，期望包含 %s", stdout.String(), path)
	}
}

func TestSkillProjectRejectsDest(t *testing.T) {
	var stdout, stderr bytes.Buffer
	code := Run([]string{"skill", "install", "--project", "--dest", t.TempDir(), "--text"}, &stdout, &stderr)
	if code != 2 {
		t.Fatalf("退出码 = %d，stdout = %s", code, stdout.String())
	}
	if !strings.Contains(stdout.String(), "--project 和 --dest 只能使用一个") {
		t.Fatalf("错误输出 = %s", stdout.String())
	}
}

func TestSkillPathPipedOutputsJSON(t *testing.T) {
	root := t.TempDir()
	t.Setenv("HOME", root)
	var stdout, stderr bytes.Buffer
	if code := Run([]string{"skill", "path", "--client", "codex"}, &stdout, &stderr); code != 0 {
		t.Fatalf("skill path 退出码 = %d，stdout = %s", code, stdout.String())
	}
	var payload map[string]any
	if err := json.Unmarshal(stdout.Bytes(), &payload); err != nil {
		t.Fatalf("管道输出不是 JSON：%v\n%s", err, stdout.String())
	}
	if payload["command"] != "skill" {
		t.Fatalf("command = %v", payload["command"])
	}
}

func TestSkillUnknownClientAndAction(t *testing.T) {
	for _, args := range [][]string{
		{"skill", "path", "--client", "unknown"},
		{"skill", "bogus"},
	} {
		var stdout, stderr bytes.Buffer
		if code := Run(args, &stdout, &stderr); code != 2 {
			t.Fatalf("tct %s 退出码 = %d，stdout = %s", strings.Join(args, " "), code, stdout.String())
		}
	}
}

func TestSkillFlagsAfterSubcommand(t *testing.T) {
	root := t.TempDir()
	t.Setenv("HOME", root)
	for _, args := range [][]string{
		{"skill", "path", "--client", "codex", "--text"},
		{"skill", "--client", "codex", "path"},
	} {
		var stdout, stderr bytes.Buffer
		if code := Run(args, &stdout, &stderr); code != 0 {
			t.Fatalf("tct %s 退出码 = %d，stdout = %s", strings.Join(args, " "), code, stdout.String())
		}
		want := filepath.Join(root, ".codex", "skills", "tct", "SKILL.md")
		if !strings.Contains(stdout.String(), want) {
			t.Fatalf("tct %s 输出 = %s，期望包含 %s", strings.Join(args, " "), stdout.String(), want)
		}
	}
}

func TestSkillActionRequiredWhenFlagsSet(t *testing.T) {
	for _, args := range [][]string{
		{"skill", "--client", "bogus", "--text"},
		{"skill", "--project", "--text"},
	} {
		var stdout, stderr bytes.Buffer
		if code := Run(args, &stdout, &stderr); code != 2 {
			t.Fatalf("tct %s 退出码 = %d，stdout = %s", strings.Join(args, " "), code, stdout.String())
		}
		if strings.Contains(stdout.String(), "name: tct") {
			t.Fatalf("tct %s 不应输出 Skill 正文：%s", strings.Join(args, " "), stdout.String())
		}
		if !strings.Contains(stdout.String(), "需要 show、path 或 install") {
			t.Fatalf("tct %s 错误输出 = %s", strings.Join(args, " "), stdout.String())
		}
	}
}

func TestSkillHelpSkipsOptionValues(t *testing.T) {
	for _, args := range [][]string{
		{"skill", "--client", "codex", "path", "--help"},
		{"skill", "--dest", "/tmp/x", "install", "--help"},
	} {
		var stdout, stderr bytes.Buffer
		if code := Run(args, &stdout, &stderr); code != 0 {
			t.Fatalf("tct %s 退出码 = %d，stdout = %s", strings.Join(args, " "), code, stdout.String())
		}
		if strings.Contains(stdout.String(), "未知子命令") {
			t.Fatalf("tct %s 帮助误判子命令：%s", strings.Join(args, " "), stdout.String())
		}
		if !strings.Contains(stdout.String(), "tct skill path") && !strings.Contains(stdout.String(), "tct skill install") {
			t.Fatalf("tct %s 缺少子命令帮助：%s", strings.Join(args, " "), stdout.String())
		}
	}
}
