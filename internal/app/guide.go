package app

import (
	"io"
	"strings"
)

var guideTexts = map[string]string{
	"quickstart": `tct 快速开始

1. 安装并确认版本
   go install github.com/hangone/TempCloudTunnel/cmd/tct@latest
   tct --version

2. 看一遍首次使用流程
   tct quickstart
   这条命令显示配置、体检、选型、创建和清理步骤，不创建资源。

3. 配置腾讯云凭据
   tct init
   输入 SecretId 和 SecretKey。工具会验证凭据并保存到 ~/.config/tct/credentials.json。

4. 查看价格
   tct plan
   输出按小时价排序的 SPOTPAID 机型。region、zone、instance_type 和 hourly 是主要字段。

5. 一次完成创建和出口检查
   tct quickstart --yes
   确认后依次执行体检、选型和创建，会创建按秒计费的抢占式实例。

   也可以分步执行：
   tct up --ttl 2h
   工具会创建安全组、抢占式实例和 SSH 隧道，在本机启动 socks5h://127.0.0.1:1080。

6. 验证出口
   tct check

7. 在当前 shell 使用代理
   eval "$(tct env)"
   curl https://api.ipify.org

8. 打开远端 shell
   tct shell

9. 执行一次性命令
   tct exec -- uname -a

10. 查看状态和日志
   tct tui
   tct status
   tct logs --lines 100
   tct tui 打开交互面板，按键刷新、检查出口、打开 shell、查看日志和销毁实例。

11. 清理资源
   tct down
   到期实例也会被本地 watchdog 或 tct reap 自动回收。

终端里直接运行命令时输出中文表格和状态面板，输出接到管道或文件时输出 JSON。人类阅读时保持默认设置，脚本和 Agent 调用时加 --json。

不传 --ttl 时实例不会自动过期，会持续计费。创建时显式传入 --ttl 2h 这类时间。

给 Agent 安装 Skill：
   tct skill install --client codex

在终端里查看全部主题：
   tct guide
   tct help COMMAND

完整教程：docs/tutorial.md
`,
	"credentials": `腾讯云凭据配置

创建子账号
1. 登录腾讯云控制台，进入访问管理 CAM。
2. 新建子用户，选择可编程访问，生成 SecretId 和 SecretKey。
3. 授予最小权限：CVM 的查询、创建、终止实例权限，VPC 的安全组创建和删除权限。

交互配置
   tct init

非交互配置
   tct init --secret-id AKID... --secret-key ... --non-interactive

凭据读取顺序
1. 环境变量 TENCENTCLOUD_SECRET_ID 和 TENCENTCLOUD_SECRET_KEY
2. --credentials PATH
3. TCT_CRED
4. ~/.config/tct/credentials.json
5. 当前目录 .tct/credentials.json，需要设置 TCT_ALLOW_PROJECT_CREDENTIALS=1

检查
   tct doctor
   tct regions

权限不足时，检查 CAM 策略是否包含：
   cvm:DescribeRegions
   cvm:DescribeZoneInstanceConfigInfos
   cvm:DescribeImages
   cvm:DescribeInstances
   cvm:RunInstances
   cvm:TerminateInstances
   vpc:CreateSecurityGroupWithPolicies
   vpc:DeleteSecurityGroup
`,
	"agent": `给 AI Agent 的调用说明

Agent 调用管理命令时显式加 --json。终端默认输出中文文本，管道默认输出 JSON，显式参数让结果不受终端类型影响。

推荐写法：
   tct status --json
   tct plan --max-hourly 0.08 --json
   tct up --ttl 2h --json

成功响应：
   {"ok":true,"command":"up","data":{...},"generated_at":"..."}

失败响应：
   {"ok":false,"command":"up","error":{"code":"NO_SELLABLE_CANDIDATE","message":"...","hint":"..."},"generated_at":"..."}

退出码
   0 成功
   1 运行或业务错误
   2 命令或参数错误

标准流程
1. tct commands --json 读取命令目录。
2. tct plan --json 选择候选机型，读取 data.recommended。
3. tct up --ttl 2h --json 创建实例和代理。
4. tct check --json 验证出口 IP。
5. tct exec --json -- COMMAND 执行任务。
6. tct down --json 清理资源。

成本规则
- 每个 up 都设置 --ttl。
- 任务结束立即 down。
- 失败时读取 error.code，按错误码决定重试或停止。
- 不要用 shell 拼 JSON，直接读取 stdout。

完整契约：docs/agent-integration.md
`,
	"mcp": `MCP 接入

启动服务
   tct mcp

Codex config.toml
   [mcp_servers.tct]
   command = "tct"
   args = ["mcp"]

Claude Desktop claude_desktop_config.json
   {
     "mcpServers": {
       "tct": {
         "command": "tct",
         "args": ["mcp"]
       }
     }
   }

Claude Code
   claude mcp add tct -- tct mcp

可用工具
   quickstart、plan、up、status、check、exec、logs、doctor、regions、list、down

可用资源
   tct://status、tct://commands、tct://state、tct://skill

可用提示词
   open-cheap-proxy、diagnose-proxy

打印配置
   tct mcp --print-config codex
   tct mcp --print-config claude
   tct mcp --print-config cursor
   tct mcp --print-config vscode
   tct mcp --print-config claude-code

完整文档：docs/mcp.md
`,
	"skill": `给 Agent 安装 tct Skill

Skill 是一份 SKILL.md 操作说明。Agent 读取后知道 tct 的适用场景、标准流程、JSON 参数、成本规则和错误恢复动作。

安装到 Codex
   tct skill install --client codex
   目标路径：~/.codex/skills/tct/SKILL.md

安装到 Claude Code
   tct skill install --client claude
   目标路径：~/.claude/skills/tct/SKILL.md

安装到当前项目的 .agents 目录
   tct skill install --project
   目标路径：当前目录/.agents/skills/tct/SKILL.md

安装到自定义位置
   tct skill install --dest ./skills/tct/SKILL.md

查看内置内容
   tct skill show

查看目标路径
   tct skill path --client codex
   tct skill path --project

升级 tct 后刷新 Skill
   tct skill install --client codex --force

安装命令默认拒绝覆盖已有文件。确认替换旧版本时加 --force。安装后新开一个 Agent 会话，客户端会读取新的 SKILL.md。

Skill 和 MCP 可以同时使用。Skill 提供流程和成本规则，MCP 提供带 schema 的结构化工具。完整说明：docs/skill.md
`,
	"troubleshooting": `常见问题排查

CREDENTIALS_MISSING
   运行 tct init，或设置 TENCENTCLOUD_SECRET_ID 和 TENCENTCLOUD_SECRET_KEY。

CREDENTIAL_VERIFY_FAILED
   检查 SecretKey 是否完整，子账号是否有 cvm:DescribeRegions 权限。

NO_SELLABLE_CANDIDATE
   放宽 --max-hourly，去掉 --region 或 --instance-type，再运行 tct plan。

IMAGE_INCOMPATIBLE
   去掉 --image-id，让工具自动选择官方 Ubuntu 镜像。

STATE_BUSY
   另一个 tct 命令正在修改状态。等待它结束，或用 --state-dir 指定独立目录。

LISTEN_PORT_INVALID 或端口占用
   tct doctor
   tct up --listen-port 1081

PROXY_START_FAILED
   tct logs
   检查实例安全组是否允许当前公网 IP 的 SSH，网络是否可达。

SSH 主机键不匹配
   实例重建后 IP 可能复用。确认实例 ID 后运行 ssh-keygen -R IP -f ~/.local/state/tct/known_hosts，再重试。

INSTANCE_TERMINATE_UNCONFIRMED
   tct status
   tct down
   资源记录会保留，后续命令继续核对。

完整排错：docs/troubleshooting.md
`,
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
