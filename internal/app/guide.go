package app

import (
	"io"
	"strings"
)

const guideIndex = `教程主题
  tct guide quickstart       快速开始
  tct guide credentials      权限和凭据
  tct guide troubleshooting  错误码排查
  tct guide agent            JSON 调用
  tct guide mcp              接入 MCP
  tct guide skill            安装 Skill`

const guideFooter = "运行 tct help guide 查看全部主题。\n"

var guideTexts = map[string]string{
	"quickstart": `tct 快速开始
运行 tct 打开交互面板，按 ? 查快捷键。

1. 配置凭据，查看价格
  tct quickstart        只预览步骤
  tct init              配置腾讯云凭据
  tct plan              查看机型和小时价

2. 创建代理，实例按秒计费，公网流量另计
  tct quickstart --yes --ttl ` + defaultQuickstartTTL + `
  eval "$(tct env)"     Bash/Zsh 启用
  tct check             验证出口 IP

3. 任务结束后清理资源
  tct down              停代理，终止实例

` + guideIndex + `
目录 tct help guide  参数 tct help up
`,
	"credentials": `腾讯云凭据配置
在腾讯云访问管理 CAM 创建子用户。
可编程访问会生成 SecretId 和 SecretKey。
  tct init       验证并保存凭据
  tct doctor     检查环境和在线认证

凭据读取顺序
1. 环境变量 TENCENTCLOUD_SECRET_ID
   TENCENTCLOUD_SECRET_KEY
   TENCENTCLOUD_SESSION_TOKEN 可选
2. --credentials PATH 或 TCT_CRED
3. $XDG_CONFIG_HOME/tct/credentials.json
4. ~/.config/tct/credentials.json
5. 项目目录 .tct/credentials.json
   设置 TCT_ALLOW_PROJECT_CREDENTIALS=1

核对 CAM 权限
  cvm:DescribeRegions cvm:DescribeImages
  cvm:DescribeZoneInstanceConfigInfos
  cvm:DescribeInstances cvm:RunInstances
  cvm:TerminateInstances
  vpc:CreateSecurityGroupWithPolicies
  vpc:DeleteSecurityGroup
` + guideFooter,
	"agent": `给 AI Agent 的调用说明
管理命令加 --json，从 stdout 读取结果。
  tct commands --json      读取命令目录
  tct plan --max-hourly 0.08 --json
    查看 data.recommended

实例按秒计费，公网流量另计。
  tct up --ttl 2h --json   设置回收时间
  tct check --json         验证出口 IP
  tct exec --json -- date  查看远端时间
  tct down --json          清理资源

读取响应
  ok 为 true 时读取 data。
  ok 为 false 时读取以下字段。
  error.code、error.message、error.hint

退出码
  0  成功
  1  运行或业务错误
  2  命令或参数错误

详见 docs/agent-integration.md
` + guideFooter,
	"mcp": `MCP 接入

选择客户端，打印对应的配置
  tct mcp --print-config codex
  tct mcp --print-config claude
  tct mcp --print-config cursor
  tct mcp --print-config vscode
  tct mcp --print-config claude-code

在 Claude Code 注册服务
  claude mcp add tct -- tct mcp
  tct mcp  手动启动 stdio 服务

可用工具
  quickstart plan up status check exec
  logs doctor regions list stop restart
  terminate reap down

资源    tct://status、tct://commands
        tct://state、tct://skill
提示词  open-cheap-proxy、diagnose-proxy

详见 docs/mcp.md
` + guideFooter,
	"skill": `给 Agent 安装 tct Skill

SKILL.md 说明调用流程、计费和排错步骤。

查看内容和安装位置
  tct skill show
  tct skill path --client codex
  tct skill path --project

选择一个安装位置
  tct skill install --client codex
    ~/.codex/skills/tct/SKILL.md
  tct skill install --client claude
    ~/.claude/skills/tct/SKILL.md
  tct skill install --project
    .agents/skills/tct/SKILL.md
  tct skill install --dest ./SKILL.md

升级 tct 后用 --force 替换已有文件
  tct skill install --force

新开会话即可加载 Skill。
详见 docs/skill.md
` + guideFooter,
	"troubleshooting": `常见问题排查

CREDENTIALS_MISSING
  tct init  详见 tct guide credentials
CREDENTIAL_VERIFY_FAILED
  核对密钥和 cvm:DescribeRegions 权限。
NO_SELLABLE_CANDIDATE
  放宽 --max-hourly，或去掉 --image-id。
STATE_BUSY / 端口占用
  等待结束，或用 --listen-port 换端口。
PROXY_START_FAILED / PROXY_NOT_RUNNING
  运行 tct logs 和 tct restart。
INSTANCE_PROTECTED / RESTRICTED
  关闭保护，核对受限状态和操作记录。
QUICKSTART_FAILED
  按 details.steps 处理，或 tct down。
SSH 主机键变化
  核对实例 ID 和主机键后再更新记录。
INSTANCE_TERMINATE_UNCONFIRMED
  tct status 核对，tct down 清理。

详见 docs/troubleshooting.md
` + guideFooter,
}

func runGuide(options commandOptions, stdout io.Writer) int {
	topic := "quickstart"
	if len(options.SubcommandArgs) > 1 {
		return renderFailure(stdout, "guide", fail("GUIDE_TOPIC_UNKNOWN", "tct guide 只接受一个教程主题。"), options.Text)
	}
	if len(options.SubcommandArgs) == 1 {
		topic = options.SubcommandArgs[0]
	}
	text, ok := guideTexts[topic]
	if !ok {
		return renderFailure(stdout, "guide", fail("GUIDE_TOPIC_UNKNOWN", "未知教程：%s。可用 %s。", topic, strings.Join(guideTopics(), ", ")), options.Text)
	}
	if options.JSON {
		return renderSuccessJSON(stdout, "guide", map[string]any{"topic": topic, "content": text})
	}
	_, _ = io.WriteString(stdout, text)
	return 0
}

func guideTopics() []string {
	return []string{"quickstart", "credentials", "agent", "mcp", "skill", "troubleshooting"}
}
