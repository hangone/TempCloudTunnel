package app

import (
	_ "embed"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

//go:embed skilldata/SKILL.md
var embeddedSkill string

func runSkillCommand(options commandOptions, stdout io.Writer) int {
	reject := func(err *Error) int {
		return renderFailure(stdout, "skill", err, options.Text)
	}
	action := "show"
	switch len(options.SubcommandArgs) {
	case 0:
		if options.SkillFlagsSet {
			return reject(failHint("ARGUMENT_INVALID", "tct skill 需要 show、path 或 install 子命令。",
				"用法：tct skill show|path|install；示例：tct skill install --client codex。"))
		}
	case 1:
		action = strings.ToLower(strings.TrimSpace(options.SubcommandArgs[0]))
	default:
		return reject(fail("ARGUMENT_INVALID", "tct skill 只接受一个子命令：show、path 或 install。"))
	}
	if options.SkillProject && strings.TrimSpace(options.SkillDest) != "" {
		return reject(fail("ARGUMENT_INVALID", "--project 和 --dest 只能使用一个。"))
	}

	switch action {
	case "show":
		if options.JSON {
			return renderSuccessJSON(stdout, "skill", map[string]any{
				"action":  action,
				"name":    "tct",
				"content": embeddedSkill,
			})
		}
		if _, err := io.WriteString(stdout, embeddedSkill); err != nil {
			return 1
		}
		return 0
	case "path", "install":
	default:
		return reject(fail("SKILL_ACTION_UNKNOWN", "未知 Skill 操作：%s。可用 show、path、install。", action))
	}

	path, err := skillInstallPath(options)
	if err != nil {
		return reject(err)
	}
	data := map[string]any{
		"action":  action,
		"client":  skillTargetClient(options),
		"project": options.SkillProject,
		"path":    path,
	}
	if action == "install" {
		created, installErr := installSkill(path, options.SkillForce)
		if installErr != nil {
			return reject(installErr)
		}
		next := skillInstallNext(options)
		if options.Text {
			_, _ = fmt.Fprintf(stdout, "Skill %s：%s\n", boolLabel(created, "已安装", "已更新"), path)
			_, _ = fmt.Fprintln(stdout, next)
			return 0
		}
		data["created"] = created
		data["next"] = next
	} else if options.Text {
		if _, err := fmt.Fprintf(stdout, "Skill 安装路径：%s\n", path); err != nil {
			return 1
		}
		return 0
	}
	return renderSuccessJSON(stdout, "skill", data)
}

func skillInstallPath(options commandOptions) (string, *Error) {
	if custom := strings.TrimSpace(options.SkillDest); custom != "" {
		path, err := expandPath(custom)
		if err != nil {
			return "", fail("SKILL_PATH_INVALID", "无法解析 Skill 路径：%v", err)
		}
		info, statErr := os.Stat(path)
		if statErr != nil && !errors.Is(statErr, fs.ErrNotExist) {
			return "", fail("SKILL_PATH_INVALID", "无法读取 Skill 路径 %s：%v", path, statErr)
		}
		if (info != nil && info.IsDir()) || (info == nil && filepath.Ext(path) == "") {
			path = filepath.Join(path, "SKILL.md")
		} else if info != nil && !info.Mode().IsRegular() {
			return "", fail("SKILL_PATH_INVALID", "Skill 目标必须是普通文件：%s", path)
		}
		if filepath.Base(path) != "SKILL.md" {
			return "", fail("SKILL_PATH_INVALID", "Skill 文件名必须是 SKILL.md：%s", path)
		}
		return path, nil
	}
	client := skillTargetClient(options)
	codexHome := strings.TrimSpace(os.Getenv("CODEX_HOME"))
	var root string
	switch {
	case client == "agents":
		working, err := os.Getwd()
		if err != nil {
			return "", fail("SKILL_PATH_INVALID", "无法读取当前目录：%v", err)
		}
		root = filepath.Join(working, ".agents")
	case client == "codex" && codexHome != "":
		var err error
		root, err = expandPath(codexHome)
		if err != nil {
			return "", fail("SKILL_PATH_INVALID", "无法解析 CODEX_HOME：%v", err)
		}
	case client == "codex" || client == "claude":
		home, err := os.UserHomeDir()
		if err != nil {
			return "", fail("HOME_UNAVAILABLE", "无法确定用户主目录：%v", err)
		}
		root = filepath.Join(home, "."+client)
	default:
		return "", fail("SKILL_CLIENT_UNKNOWN", "未知客户端：%s。可用 codex、claude、agents。", options.SkillClient)
	}
	return filepath.Join(root, "skills", "tct", "SKILL.md"), nil
}

func skillTargetClient(options commandOptions) string {
	if options.SkillProject {
		return "agents"
	}
	return skillClientName(options.SkillClient)
}

func skillClientName(client string) string {
	client = strings.TrimSpace(client)
	switch strings.ToLower(client) {
	case "codex":
		return "codex"
	case "claude":
		return "claude"
	case "agents":
		return "agents"
	default:
		return client
	}
}

func installSkill(path string, force bool) (bool, *Error) {
	info, statErr := os.Stat(path)
	created := errors.Is(statErr, fs.ErrNotExist)
	fileMode := fs.FileMode(0o644)
	if statErr == nil {
		if !info.Mode().IsRegular() {
			return false, fail("SKILL_PATH_INVALID", "Skill 目标必须是普通文件：%s", path)
		}
		if !force {
			return false, fail("SKILL_FILE_EXISTS", "Skill 文件已存在：%s。运行 tct skill install --client codex --force 覆盖。", path)
		}
		fileMode = info.Mode().Perm()
	} else if !created {
		return false, fail("SKILL_PATH_INVALID", "无法检查 Skill 文件 %s：%v", path, statErr)
	}
	directory := filepath.Dir(path)
	if err := os.MkdirAll(directory, 0o755); err != nil {
		return false, fail("SKILL_WRITE_FAILED", "无法创建 Skill 目录 %s：%v", directory, err)
	}
	temp, err := os.CreateTemp(directory, ".SKILL-*.tmp")
	if err != nil {
		return false, fail("SKILL_WRITE_FAILED", "无法在 %s 创建临时文件：%v", directory, err)
	}
	tempPath := temp.Name()
	defer os.Remove(tempPath)
	if _, err := temp.WriteString(embeddedSkill); err != nil {
		temp.Close()
		return false, fail("SKILL_WRITE_FAILED", "无法写入 Skill 文件：%v", err)
	}
	if err := temp.Chmod(fileMode); err != nil {
		temp.Close()
		return false, fail("SKILL_WRITE_FAILED", "无法设置 Skill 文件权限：%v", err)
	}
	if err := temp.Sync(); err != nil {
		temp.Close()
		return false, fail("SKILL_WRITE_FAILED", "无法同步 Skill 文件：%v", err)
	}
	if err := temp.Close(); err != nil {
		return false, fail("SKILL_WRITE_FAILED", "无法关闭 Skill 临时文件：%v", err)
	}
	if err := os.Rename(tempPath, path); err != nil {
		return false, fail("SKILL_WRITE_FAILED", "无法保存 Skill 文件 %s：%v", path, err)
	}
	if err := syncDirectory(directory); err != nil {
		return false, fail("SKILL_WRITE_FAILED", "无法同步 Skill 目录 %s：%v", directory, err)
	}
	return created, nil
}

func skillInstallNext(options commandOptions) string {
	switch skillTargetClient(options) {
	case "agents":
		return "项目里的 Agent 会读取这个 Skill。"
	case "codex":
		return "重启 Codex 或新开会话后生效。"
	case "claude":
		return "新开 Claude Code 会话后生效。"
	default:
		return "新开 Agent 会话后生效。"
	}
}
