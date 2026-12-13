---
name: tct
description: 用腾讯云抢占式 CVM 创建临时公网出口，拿到 SSH shell 和本机 SOCKS5 代理。终端输出中文表格和 tct tui 面板，Agent 用 Skill、MCP 或 --json 读取结构化数据。适合临时代理、跨地域访问和远程排障。
---

# tct 使用指南

`tct` 是单二进制命令行工具。它在腾讯云创建按秒计费的抢占式 CVM，自动配置安全组和 SSH 隧道，在本机监听 `socks5h://127.0.0.1:1080`，并提供交互式 shell 和一次性远程命令。

## 适用场景

- 需要临时公网出口，用完立即释放。
- 需要一台低价 Linux 机器执行几条命令。
- 需要从指定地域访问服务。
- 需要把浏览器、curl、git、npm 的流量转到临时出口。
- 需要在自动化流程里创建和销毁云主机。

## 安装

```bash
go install github.com/hangone/TempCloudTunnel/cmd/tct@latest
tct --version
```

终端补全让命令名、参数和枚举值可以按 Tab 补全：

```bash
tct completion zsh > ~/.zfunc/_tct
tct completion bash > /etc/bash_completion.d/tct
tct completion fish | source
tct completion powershell | Out-String | Invoke-Expression
```

写完文件后新开一个 shell，或者运行 `source ~/.zfunc/_tct` 后立即生效。

## 前置条件

1. 腾讯云账号和一组 CAM 密钥。
2. 本机安装 `tct`，`tct --version` 能输出版本号。
3. 本机能访问腾讯云 API，能连接实例的 22 端口。
4. 已执行 `tct init`，凭据写入 `~/.config/tct/credentials.json`。
5. 已运行 `tct doctor`，终端显示“检查结果：可以使用”。

检查环境：

```bash
tct --version
tct doctor
```

Agent 运行 `tct doctor --json`，读取 `data.ready`。`doctor` 失败时先运行 `tct init` 写入凭据，再检查状态目录 `~/.local/state/tct` 的权限是否为 `0700`。

`doctor` 检查 `go`、`platform`、`state_dir`、`credentials`、`cloud_client`、`proxy_status`、`default_port`。有凭据时再检查 `credentials_online`。

## 人类模式

在终端运行管理命令，输出是中文表格和状态面板，每行给出检查项和当前值。命令失败时终端依次显示错误原因、建议动作和错误码。

在终端不带参数运行 `tct` 会显示欢迎页和第一步命令。

打开交互式控制面板：

```bash
tct tui
```

面板显示实例、代理、云端状态、SOCKS 地址、到期时间和快捷动作。按键：`n` 创建，`r` 刷新，`c` 检查出口，`s` 打开 shell，`l` 查看日志，`d` 销毁，`q` 退出。`n` 和 `d` 需要连按两次确认。`tct tui` 需要交互式终端，从脚本、CI 或管道启动时返回 `INTERACTIVE_TERMINAL_REQUIRED`，退出码 `1`。加上 `--json` 后直接输出面板快照：

```bash
tct tui --json
```

返回四个字段：

- `data.ready`：凭据、状态目录和监听端口是否就绪。
- `data.hints`：下一步建议。
- `data.actions`：可执行动作列表。
- `data.status`：实例和代理的当前状态。

人类有三个入口：

| 入口 | 用途 |
| --- | --- |
| `tct tui` | 打开面板，看实例、代理、到期时间和快捷动作 |
| `tct quickstart` | 走首次流程，加 `--yes --ttl 2h` 一次完成创建 |
| `tct status` | 看一行结论和下一步命令 |

第一次使用按 `tct quickstart`、`tct quickstart --yes --ttl 2h`、`tct tui` 的顺序走。`tct tui` 在创建前后都能打开。

## Agent 模式

Agent 有三个入口，任选其一：

1. Skill：读取这份 `SKILL.md`，按标准流程调用 CLI。
2. MCP：运行 `tct mcp`，读取工具返回的 `structuredContent`。
3. CLI：在管理命令后加 `--json`。

Agent 统一从 JSON 字段或 MCP `structuredContent` 取值，中文表格和面板只给人类看。表格的列宽、对齐和颜色随终端变化，按文本解析会读错字段。

三种入口的数据字段一致。`--json` 响应的 `data` 与 MCP 工具的 `structuredContent` 使用同一份结构。

Agent 上手时先读 `tct guide agent` 和 `tct commands --json`，前者给出调用约定，后者给出全部 26 个命令的参数表。

## 输出约定

默认模式是 `auto`。标准输出是终端时输出中文表格和状态面板，标准输出接到管道或文件时输出 JSON。

输出模式按下面的优先级决定：

| 优先级 | 设置方式 | 生效范围 |
| --- | --- | --- |
| 1 | `--text` 或 `--json` | 单次调用，覆盖其他设置 |
| 2 | `--output MODE`，MODE 取 `auto`、`text`、`json` | 单次调用 |
| 3 | 配置文件 `output` | 长期默认值 |
| 4 | 内置 `auto` | 没有显式设置时使用 |

同一命令里同时出现 `--text` 和 `--json` 返回 `ARGUMENT_INVALID`，退出码 `2`。

Agent 和脚本调用管理命令时加上 `--json`。显式参数让输出与终端类型无关，解析结果稳定。

```bash
tct status --json
tct plan --json
tct up --ttl 1h --json
tct status --output json
```

输出例外：

- `tct env` 始终输出 shell 脚本。
- `tct completion` 默认输出补全脚本，加 `--json` 返回 `data.shell` 和 `data.script`。
- `tct guide` 和 `tct help` 输出说明文本。

配置文件里的 `output` 作为长期默认值。终端一直显示 JSON 时，运行：

```bash
tct config get output
tct config set output auto
```

临时恢复一次中文输出用 `--text` 或 `--output text`：

```bash
tct status --text
tct status --output text
tct --output text status
```

成功响应：

```json
{"ok": true, "command": "up", "data": {}, "generated_at": "2026-12-13T02:00:00Z"}
```

失败响应：

```json
{"ok": false, "command": "up", "error": {"code": "NO_SELLABLE_CANDIDATE", "message": "...", "details": {}, "hint": "..."}, "generated_at": "2026-12-13T02:00:00Z"}
```

判断顺序：先看进程退出码，再看 `ok`，最后读 `error.code`。`message` 展示给用户，逻辑分支只依赖 `error.code`。

退出码：`0` 成功，`1` 运行或业务错误，`2` 参数错误。

需要完整参数结构时读取命令目录：

```bash
tct commands --json
```

## 标准流程

推荐顺序：`quickstart` 看步骤，`plan` 查价，`up` 创建，`check` 验证，`exec` 或 `shell` 使用，`down` 清理。创建完成后随时可以运行 `tct tui` 查看面板。

人类在终端里按顺序复制每条命令执行，默认输出中文表格。Agent 在每条管理命令后加 `--json`，读取 `data` 字段。

### 1. 查看首次使用步骤

```bash
tct quickstart
```

这个命令列出 `credentials`、`doctor`、`plan`、`up`、`check`、`down` 六步和对应命令。它不访问腾讯云，不创建资源。

机器可读的版本：

```bash
tct quickstart --json
```

`data.dry_run` 为 `true`，`data.steps` 是六步状态表，`data.next_command` 是下一步命令。

确认后一次跑完：

```bash
tct quickstart --yes --ttl 2h --max-hourly 0.08
```

`--yes` 依次执行 `doctor`、`plan`、`up`、`check`，会创建按秒计费的抢占式实例。默认 TTL 是 `2h`。跑完后终端显示“下一步”命令，通常是 `eval "$(tct env)"`。

### 2. 查价

```bash
tct plan --max-hourly 0.08
```

终端输出推荐机型和候选表格，按小时价排序。没有可售机型时命令以 `NO_SELLABLE_CANDIDATE` 结束，向用户报告候选为空。`plan` 只查询价格，运行结束后云上资源保持原样。

Agent 加 `--json`，读取 `data.recommended.hourly` 和 `data.count`。

### 3. 创建

```bash
tct up --ttl 1h --max-hourly 0.08
```

每次创建都传 `--ttl`。`up` 不传 `--ttl` 时使用配置文件里的 `ttl`，默认配置的 `ttl` 为空，实例会持续计费到手动清理。实例创建和 SSH 就绪通常需要 1 到 3 分钟，`--wait-timeout` 默认 `12m`。

Agent 加 `--json` 后读取以下字段：

- `data.active` 为 `true` 表示实例可用。
- `data.proxy.state` 为 `running` 表示本机 SOCKS5 已启动。
- `data.instance.id` 是实例 ID，`data.instance.ip` 是公网 IP。
- `data.socks_url` 是代理地址，`data.expires_at` 是到期时间。
- `data.reused` 为 `true` 表示复用了已有实例。

带 `--no-proxy` 时只创建实例，本地代理保持关闭。

### 4. 验证出口

```bash
tct check
```

终端输出出口 IP 和耗时。Agent 加 `--json` 后读取 `data.exit_ip`，这个值与 `tct status --json` 返回的 `data.instance.ip` 一致时链路正常。

### 5. 查看面板

```bash
tct tui
```

面板集中显示实例 ID、公网 IP、代理状态、SOCKS 地址、到期时间和建议动作。需要机器读取时加 `--json`，返回 `data.ready`、`data.hints`、`data.actions` 和 `data.status`。

只要一行结论时用 `tct status`。

### 6. 使用代理

在人类终端里注入代理变量：

```bash
eval "$(tct env)"
```

`tct env` 输出八个变量：`ALL_PROXY`、`all_proxy`、`HTTP_PROXY`、`http_proxy`、`HTTPS_PROXY`、`https_proxy`、`NO_PROXY`、`no_proxy`。sh、bash、zsh 格式还会执行 `unset SOCKS5_PROXY`。

只让单条命令走代理：

```bash
curl --socks5-hostname 127.0.0.1:1080 https://api.ipify.org
```

代理变量固定使用 `socks5h://`。改成 `http://127.0.0.1:1080` 后客户端会发 HTTP CONNECT，本地监听直接断开连接。

### 7. 执行远程命令

一次性命令：

```bash
tct exec -- uname -a
tct exec --timeout 30s -- df -h
```

Agent 加 `--json` 后读取 `data.exit_code`、`data.stdout`、`data.stderr`。远端命令退出码非零时，进程用远端退出码结束，结果在 `error.details` 里，错误码为 `REMOTE_COMMAND_FAILED`。

长任务加 `--stream` 查看实时输出。`--stream` 输出原始字节流，解析结果时用普通调用。

交互式 shell 需要真实终端：

```bash
tct shell
```

Agent 环境用 `tct exec` 执行命令。`tct shell` 缺少终端时返回 `INTERACTIVE_TERMINAL_REQUIRED`。

### 8. 清理

```bash
tct down
```

终端输出实例终止结果和安全组删除结果。Agent 加 `--json` 后读取 `data.instance.terminated` 和 `data.security_group.deleted`。`data.instance.terminated` 为 `false` 时资源仍在计费，按 `data.instance.errors` 处理后重新执行 `tct down`。

`down` 可以重复执行，会继续清理上次未完成的步骤。

## 常用命令速查

| 目的 | 命令 |
| --- | --- |
| 打开交互式面板 | `tct tui` |
| 读取面板 JSON 快照 | `tct tui --json` |
| 查看首次使用步骤 | `tct quickstart` |
| 一次完成检查、创建和验证 | `tct quickstart --yes --ttl 2h` |
| 配置凭据 | `tct init` |
| 检查环境和凭据 | `tct doctor` |
| 查询低价机型 | `tct plan --max-hourly 0.08` |
| 创建实例和代理 | `tct up --ttl 2h` |
| 查看状态 | `tct status` |
| 验证出口 IP | `tct check` |
| 启用代理变量 | `eval "$(tct env)"` |
| 打开远端 shell | `tct shell` |
| 执行一条远程命令 | `tct exec -- uname -a` |
| 查看代理日志 | `tct logs --lines 200` |
| 重启本地代理 | `tct restart` |
| 只停本地代理 | `tct stop` |
| 列出本地和云端实例 | `tct list` |
| 清理实例和安全组 | `tct down` |
| 清理过期实例 | `tct reap` |
| 终止指定实例 | `tct terminate --region ap-guangzhou --instance-id ins-xxxx --yes` |
| 查看命令帮助 | `tct help COMMAND` |
| 查看内置教程 | `tct guide` |
| 输出命令目录 | `tct commands --json` |
| 启动 MCP 服务 | `tct mcp` |
| 安装 Agent Skill | `tct skill install --client codex` |

查看单个命令的完整参数：

```bash
tct help up
tct help tui
tct help skill install
tct guide troubleshooting
```

`tct` 共有 26 个命令。按类别查看：

| 类别 | 命令 |
| --- | --- |
| 入门 | `quickstart`、`tui`、`init` |
| 实例 | `plan`、`up`、`list`、`down`、`terminate`、`reap` |
| 运行 | `status`、`stop`、`restart`、`env` |
| 远程 | `shell`、`exec` |
| 诊断 | `check`、`logs`、`doctor`、`regions` |
| 配置 | `config` |
| 集成 | `completion`、`commands`、`guide`、`skill`、`mcp`、`help` |

## 腾讯云最小权限

为 `tct` 单独创建子账号，只绑定下面这条策略：

创建步骤：腾讯云控制台进入“访问管理”，新建子用户，勾选“可编程访问”，生成 SecretId 和 SecretKey，再关联这条自定义策略。SecretKey 只显示一次，当场保存。

```json
{
  "version": "2.0",
  "statement": [
    {
      "effect": "allow",
      "action": [
        "cvm:DescribeRegions",
        "cvm:DescribeZoneInstanceConfigInfos",
        "cvm:DescribeImages",
        "cvm:RunInstances",
        "cvm:DescribeInstances",
        "cvm:TerminateInstances"
      ],
      "resource": ["*"]
    },
    {
      "effect": "allow",
      "action": [
        "vpc:CreateSecurityGroupWithPolicies",
        "vpc:DeleteSecurityGroup"
      ],
      "resource": ["*"]
    }
  ]
}
```

这条策略覆盖查询地域、查询机型、创建实例、查询实例、终止实例、创建安全组和删除安全组。`vpc:DeleteSecurityGroup` 缺失时，`tct down` 会在清理阶段返回 `SECURITY_GROUP_DELETE_FAILED`。

## 成本安全规则

- 每次 `up` 都传 `--ttl`，按任务长度设置，建议控制在 2 小时以内。
- 先用 `plan` 确认小时价，再执行 `up`。
- 任务结束立即 `tct down`。
- TTL watchdog 是本机进程，依赖本机持续运行。机器休眠或关机期间计时暂停。
- 同一状态目录只记录一个实例。并发创建会返回 `STATE_BUSY`。
- 异常中断后先 `tct status`，再 `tct list`，确认云端实例和本地记录。
- 本地有记录且已过期时，先 `tct reap --dry-run` 查看，再执行 `tct reap`。
- 凭据和实例密码只保留在本机文件里，日志、回复和提交记录只写命令和结果。

`up` 响应里的 `data.expires_at` 是计费停止时间。`data.watchdog.enabled` 为 `false` 时本机不会自动清理，需要在任务结束时手动执行 `tct down`。

## 常见错误与恢复动作

| 错误码 | 原因 | 恢复动作 |
| --- | --- | --- |
| `CREDENTIALS_MISSING` | 凭据文件和环境变量都为空 | 运行 `tct init`，或设置 `TENCENTCLOUD_SECRET_ID` 和 `TENCENTCLOUD_SECRET_KEY` |
| `CREDENTIAL_VERIFY_FAILED` | 凭据在线验证失败 | 检查密钥和 `cvm:DescribeRegions` 权限，然后运行 `tct doctor` |
| `NO_SELLABLE_CANDIDATE` | 筛选条件下候选数量为 0 | 提高 `--max-hourly`，去掉 `--region` 或 `--instance-type`，再运行 `tct plan` |
| `INSTANCE_READY_FAILED` | 实例就绪时间超过 `--wait-timeout` | 提高 `--wait-timeout`，换地域重试 |
| `INSTANCE_CREATE_UNCERTAIN` | 创建结果待确认 | 运行 `tct status` 或 `tct down`，工具会按 RunID 核对 |
| `INSTANCE_QUERY_UNCONFIRMED` | 腾讯云查询结果为空 | 保留本地状态，检查网络和凭据后重试 `tct status` 或 `tct down` |
| `PROXY_START_FAILED` | 本地 SOCKS5 启动失败 | 换 `--listen-port`，查看 `tct logs` |
| `PROXY_CHECK_FAILED` | 通过代理请求失败 | 运行 `tct restart`，再运行 `tct check` |
| `PROXY_NOT_RUNNING` | 代理进程处于停止状态 | 运行 `tct up` 或 `tct restart` |
| `SSH_CONNECT_FAILED` | SSH 连接失败 | 检查安全组来源 IP 和实例状态 |
| `STATE_MISSING` | 状态文件缺失 | 先运行 `tct up` |
| `STATE_BUSY` | 状态目录被另一个进程占用 | 确认没有正在运行的 `tct` 进程，然后重试；需要并行运行时用 `--state-dir` 指定独立目录 |
| `CONFIRMATION_REQUIRED` | 破坏性操作缺少确认 | CLI 加 `--yes`，MCP 传 `confirmed: true` |
| `INTERACTIVE_TERMINAL_REQUIRED` | `tui` 或 `shell` 缺少交互式终端 | 查看状态用 `tct status` 或 `tct tui --json`，执行命令用 `tct exec` |
| `REMOTE_COMMAND_FAILED` | 远端命令退出码非零 | 读 `error.details.exit_code`、`stdout`、`stderr` |
| `REMOTE_COMMAND_TIMEOUT` | 远端命令超过 `--timeout` | 提高超时，长任务放到 `nohup` |
| `SECURITY_GROUP_DELETE_FAILED` | 安全组删除失败 | 等实例终止后重试 `tct down` |

完整错误码表见 `docs/agent-integration.md`。

端口被占用时换监听端口：

```bash
tct doctor
tct up --listen-port 1081
```

`default_port` 显示端口被占用时，换一个 `--listen-port`，或者运行 `tct config set listen_port 1081` 修改默认值。

实例重建后 IP 可能复用，SSH 主机键会变化。确认实例 ID 后删除旧记录：

```bash
ssh-keygen -R 203.0.113.10 -f ~/.local/state/tct/known_hosts
```

## 清理与残留检查

清理前用面板核对资源和到期时间：

```bash
tct tui
```

Agent 按顺序核对：

```bash
tct status --json
tct list --json
tct reap --dry-run --json
```

人类在终端运行同样的命令时去掉 `--json`，输出中文表格。

`status` 的 `data.cloud.reclaimed` 为 `true` 表示实例已被腾讯云回收。

`list` 返回云端所有带 `ManagedBy=tct` 标签的实例。`orphan` 为 `true` 表示云端有实例，本地记录缺失。

清理孤儿实例：

```bash
tct terminate --region ap-guangzhou --instance-id ins-xxxxxxxx --yes --json
```

`terminate` 要求实例带 `ManagedBy=tct` 标签，缺少 `--yes` 时返回 `CONFIRMATION_REQUIRED`。

## MCP 接入

`tct mcp` 启动 stdio MCP 服务，提供 11 个工具、4 个资源和 2 个提示词。

工具：`quickstart`、`plan`、`up`、`status`、`exec`、`check`、`down`、`logs`、`doctor`、`regions`、`list`。

资源：`tct://status`、`tct://commands`、`tct://state`、`tct://skill`。

提示词：`open-cheap-proxy`、`diagnose-proxy`。

`quickstart` 工具默认返回步骤，`apply=true` 时执行完整流程并创建计费实例，`ttl` 不传时用 `2h`。`up` 工具不传 `ttl` 时使用配置文件里的 `ttl`，默认配置没有过期时间。

参数说明用 `tct help mcp` 查看。`tct mcp --print-config CLIENT` 打印可直接写入配置文件的片段，`claude-code` 打印一条 `claude mcp add` 安装命令。

Codex 配置写入 `~/.codex/config.toml`：

```toml
[mcp_servers.tct]
command = "/usr/local/bin/tct"
args = ["mcp"]
```

`command` 填 `tct` 可执行文件的绝对路径，用 `which tct` 查到的值替换。

Claude Code 一条命令注册：

```bash
claude mcp add tct -- tct mcp
```

打印客户端配置：

```bash
tct mcp --print-config codex
tct mcp --print-config claude
tct mcp --print-config cursor
tct mcp --print-config vscode
tct mcp --print-config claude-code
```

MCP 工具参数使用下划线形式，`--max-hourly` 对应 `max_hourly`，`--listen-port` 对应 `listen_port`。`down` 工具必须传 `"confirmed": true`。

每个工具的返回值同时带文本内容和 `structuredContent`。`structuredContent` 与同命令的 `--json` 响应 `data` 是同一份结构，Agent 读取这个字段。

标准流程：`quickstart` 看步骤，`plan` 选机型，`up` 创建，`check` 验证，`exec` 执行命令，`down` 清理。交互式 `shell` 属于 CLI，MCP 用 `exec` 代替。

## 安装 Skill

Skill 就是这份 `SKILL.md`。安装到客户端的 skills 目录后，Agent 在新会话里读取。

```bash
tct skill install --client codex
tct skill install --client claude
tct skill install --client agents
```

安装位置：

- `codex`：`~/.codex/skills/tct/SKILL.md`，设置了 `CODEX_HOME` 时写入 `$CODEX_HOME/skills/tct/SKILL.md`
- `claude`：`~/.claude/skills/tct/SKILL.md`
- `agents`：当前项目 `.agents/skills/tct/SKILL.md`
- `--project`：当前项目 `.agents/skills/tct/SKILL.md`

`--project` 与 `--dest` 只能使用一个。`--project` 覆盖客户端选择，写入当前项目目录。

安装到当前项目：

```bash
tct skill install --project
tct skill install --client claude --project
```

写到指定位置：

```bash
tct skill install --dest /path/to/skills/tct/SKILL.md
tct skill install --dest ./skills/tct
```

`--dest` 指向目录时自动追加 `SKILL.md`。命令拒绝覆盖已有文件，确认替换时加 `--force`。

```bash
tct skill install --client codex --force
```

查看 Skill 内容和安装路径：

```bash
tct skill show
tct skill path --client codex
tct skill --client codex path
```

查看 Skill 子命令帮助：

```bash
tct help skill install
```

## 工作约束

- Agent 调用管理命令加 `--json`，或读 MCP 的 `structuredContent`。中文表格和面板留给人类阅读。
- 创建实例前运行 `plan`，创建时传 `--ttl`。
- 任务结束执行 `tct down`。
- 远端命令失败时读取 `error.details`，按 `exit_code` 判断。
- 用户报告资源异常时先读 `status` 和 `list`。
- 凭据、密码和完整代理日志保留在本机。
