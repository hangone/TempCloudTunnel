# MCP 服务配置与使用

适用读者：希望在 Codex、Claude Desktop、Claude Code、Cursor 或 VS Code 中直接调用 `tct` 的用户。

完成目标：把 `tct mcp` 接进 MCP 客户端，让模型能够查询价格、创建实例、执行远端命令、读取日志和销毁资源。

## 1. 工作原理

`tct mcp` 启动一个 stdio MCP 服务。客户端通过标准输入输出发送 JSON-RPC 请求，`tct` 复用同一套命令逻辑执行操作。服务进程继承当前环境的腾讯云凭据，调用时不再单独认证。

MCP 适合让模型直接调用工具。希望模型按固定流程操作、又不需要工具通道时，安装 Skill 更轻：`tct skill install --client codex`。两种方式的区别见第 11 节。

服务只管理本机 CLI 资源：

- 创建的实例、状态文件和代理都在当前用户下。
- SOCKS5 只监听回环地址，默认 `127.0.0.1:1080`。
- 工具与 CLI 共享同一个状态目录，默认 `~/.local/state/tct`。

`tct mcp` 接受三个路径选项：`--config PATH`、`--state-dir PATH`、`--credentials PATH`，以及 `--print-config CLIENT`。前三个选项和 CLI 其他命令含义相同，用来覆盖默认路径。`--json` 让 `--print-config` 输出结构化配置，`--text` 在服务模式下不改变协议输出。

`--print-config` 也接受等号写法，例如 `tct mcp --print-config=codex`。`--help` 和 `--version` 优先于其他参数处理。

工具会读取 `--config` 指向的配置文件，`region`、`max_hourly`、`name`、`listen_host`、`listen_port`、`ssh_user`、`ssh_port`、`ttl`、`bandwidth_mbps` 这些默认值同时作用于 CLI 和 MCP。工具参数优先于配置文件。`up` 不传 `ttl` 时使用配置里的 `ttl`，默认配置没有 `ttl`，实例不会自动过期。

## 2. 人类界面与 MCP 的分工

同一个二进制服务两类使用者。人类在终端直接运行命令，默认看到中文表格和状态面板。AI 通过 MCP 调用工具，或通过 Skill 用 shell 执行带 `--json` 的 CLI 命令。

| 使用方 | 入口 | 输出 |
| --- | --- | --- |
| 人类 | `tct tui`、`tct status`、`tct list`、`tct plan`、`tct doctor` | 中文表格和状态面板 |
| AI 通过 MCP | `tct mcp` 暴露的 15 个工具 | JSON-RPC，`structuredContent` 是结构化数据 |
| AI 通过 Skill 或 shell | `tct COMMAND --json` | 单个 JSON 文档 |
| 脚本和 CI | `tct COMMAND --json`，或 `--output json` | JSON |

输出模式优先级从高到低：`--json` 或 `--text`、`--output auto|text|json`、配置文件 `output`、内置 `auto`。`auto` 在终端输出中文表格和面板，在管道或文件里输出 JSON。

MCP 服务始终输出 JSON-RPC，`--text` 不改变协议内容。`tct mcp` 接受的选项是 `--config`、`--state-dir`、`--credentials`、`--print-config`、`--json`、`--text` 和帮助选项。`--output` 只作用于普通命令，`tct mcp` 不接受该选项。`tct tui` 是人机交互面板，不注册成 MCP 工具。需要面板里的状态时，Agent 调用 `tct tui --json` 或 MCP 的 `status` 工具，两者拿到同构的 `instance`、`proxy`、`cloud`、`socks_url`、`watchdog` 字段。

人类日常入口：

```bash
tct tui
tct status
tct list
tct plan
tct doctor
```

`tct tui` 显示环境、凭据、实例、代理、SOCKS URL、到期时间和快捷键动作。交互模式要求 stdin 和 stdout 都连接终端，通过管道运行返回 `INTERACTIVE_TERMINAL_REQUIRED`。脚本可用 `tct tui --json` 或 `tct tui --output json` 读取快照。

## 3. 打印客户端配置

```bash
tct mcp --print-config codex
tct mcp --print-config claude
tct mcp --print-config cursor
tct mcp --print-config vscode
tct mcp --print-config claude-code
```

`codex`、`claude`、`cursor`、`vscode` 输出可粘贴的配置片段。`claude-desktop` 和 `claude_desktop` 输出 `claude` 配置，`vs-code` 输出 `vscode` 配置，`claude-code` 输出一条 `claude mcp add` 安装命令。命令会把当前可执行文件的绝对路径写进配置，并保留你传入的 `--config`、`--state-dir`、`--credentials`。

```bash
tct mcp --state-dir /Users/you/.local/state/tct --print-config codex
```

输出。`command` 是当前可执行文件的绝对路径，传入的路径选项也已转成绝对路径：

```toml
[mcp_servers.tct]
command = "/usr/local/bin/tct"
args = ["mcp", "--state-dir", "/Users/you/.local/state/tct"]
```

不传路径时，输出只带 `args = ["mcp"]`，服务使用默认配置路径和状态目录。

客户端配置里的路径不经过 shell 展开，`~` 不会被替换成主目录。`--config`、`--state-dir` 和 `--credentials` 都写绝对路径。`--print-config` 会把传入的相对路径转换成绝对路径，同时把 `command` 写成当前二进制的绝对路径。手写配置时写成 `"~/tct-state"` 会创建一个名字是 `~` 的目录。

## 4. Codex

编辑 `~/.codex/config.toml`：

```toml
[mcp_servers.tct]
command = "tct"
args = ["mcp"]
```

客户端启动时不继承交互式 shell 的 `PATH`，`command = "tct"` 找不到二进制时改用绝对路径：

```toml
[mcp_servers.tct]
command = "/usr/local/bin/tct"
args = ["mcp"]
```

需要固定状态目录时用参数传入，`args` 里的路径会原样传给进程：

```toml
[mcp_servers.tct]
command = "/usr/local/bin/tct"
args = ["mcp", "--state-dir", "/Users/you/.local/state/tct"]
```

同一个位置也可以用环境变量：

```toml
[mcp_servers.tct]
command = "/usr/local/bin/tct"
args = ["mcp"]
env = { TCT_STATE_DIR = "/Users/you/.local/state/tct" }
```

参数优先于环境变量。`--state-dir` 和 `TCT_STATE_DIR` 都为空时使用 `~/.local/state/tct`，设置了 `XDG_STATE_HOME` 时使用 `$XDG_STATE_HOME/tct`。

凭据读取顺序与 CLI 相同：环境变量 `TENCENTCLOUD_SECRET_ID`、`TENCENTCLOUD_SECRET_KEY` 和可选的 `TENCENTCLOUD_SESSION_TOKEN`（也接受 `TENCENTCLOUD_TOKEN`）、`--credentials PATH`、`TCT_CRED`、`$XDG_CONFIG_HOME/tct/credentials.json`（未设置 `XDG_CONFIG_HOME` 时为 `~/.config/tct/credentials.json`）、项目级 `.tct/credentials.json`。环境变量要求 SecretId 与 SecretKey 同时非空；传入 `--credentials` 或设置 `TCT_CRED` 后，搜索范围限定在指定文件，文件缺失直接返回 `CREDENTIALS_MISSING`。项目级凭据默认关闭，设置 `TCT_ALLOW_PROJECT_CREDENTIALS=1`（也接受 `true`、`yes`、`on`）后纳入搜索；未开启时，凭据缺失错误在 `details.project_file` 返回项目文件路径。完整顺序和项目级开关见 `README.md` 的凭据一节。

凭据写在环境变量里：

```toml
[mcp_servers.tct]
command = "/usr/local/bin/tct"
args = ["mcp"]
env = { TENCENTCLOUD_SECRET_ID = "AKID...", TENCENTCLOUD_SECRET_KEY = "...", TENCENTCLOUD_SESSION_TOKEN = "..." }
```

`TENCENTCLOUD_SESSION_TOKEN` 只在使用临时凭据时设置。

保存后重启 Codex，在 MCP 面板确认 `tct` 已连接。

## 5. Claude Desktop

编辑配置文件：

- macOS：`~/Library/Application Support/Claude/claude_desktop_config.json`
- Windows：`%APPDATA%\Claude\claude_desktop_config.json`

```json
{
  "mcpServers": {
    "tct": {
      "command": "tct",
      "args": ["mcp"]
    }
  }
}
```

用绝对路径更稳：

```json
{
  "mcpServers": {
    "tct": {
      "command": "/usr/local/bin/tct",
      "args": ["mcp"]
    }
  }
}
```

保存后完全退出 Claude Desktop 再打开。

## 6. Claude Code

一条命令注册：

```bash
claude mcp add tct -- tct mcp
```

查看注册结果：

```bash
claude mcp list
```

也可以直接打印配置片段：

```bash
tct mcp --print-config claude-code
```

`claude-code` 输出一条 `claude mcp add` 安装命令，在终端直接执行即可完成注册。命令里的二进制路径和参数都已加引号。

自定义状态目录：

```bash
claude mcp add tct -- /usr/local/bin/tct mcp --state-dir /Users/you/.local/state/tct
```

## 7. Cursor

在项目根目录创建 `.cursor/mcp.json`：

```json
{
  "mcpServers": {
    "tct": {
      "command": "tct",
      "args": ["mcp"]
    }
  }
}
```

也可以在 Cursor 设置的 MCP 页面手动添加同样的 `command` 和 `args`。保存后在 MCP 列表里确认工具已加载。

## 8. VS Code

在项目里创建 `.vscode/mcp.json`：

```json
{
  "servers": {
    "tct": {
      "type": "stdio",
      "command": "tct",
      "args": ["mcp"]
    }
  }
}
```

打开命令面板，执行 `MCP: List Servers` 确认 `tct` 处于运行状态。

## 9. 工具参数表

| 工具 | 参数 | 说明 |
| --- | --- | --- |
| `quickstart` | `ttl`、`max_hourly`、`apply` | 默认 `apply=false`，返回检查、选型、创建和验证步骤，不访问腾讯云；`apply=true` 时执行完整流程并创建计费实例，`ttl` 默认 `2h` |
| `plan` | `region`、`zone`、`instance_type`、`image_id`、`max_hourly` | 查询可售机型，不创建资源。没有候选时返回 `isError` 和 `NO_SELLABLE_CANDIDATE` |
| `up` | `region`、`zone`、`instance_type`、`image_id`、`max_hourly`、`ttl`、`bandwidth`、`name`、`listen_host`、`listen_port`、`no_proxy`、`wait_timeout`、`ssh_source`、`security_group_id`、`ssh_user`、`ssh_port`、`ssh_bind_address`、`accept_new_host_key`、`dry_run` | 创建或复用实例并启动代理 |
| `status` | 无 | 返回实例、代理和云端状态 |
| `exec` | `command`（必填）、`timeout` | 执行一次性远端命令，返回 stdout、stderr 和 exit_code |
| `check` | `url`、`timeout` | 通过本机代理请求出口 IP 服务 |
| `logs` | `lines` | 读取代理日志最后若干行，默认 200 |
| `doctor` | 无 | 体检凭据、配置目录与文件、状态目录、端口 |
| `regions` | 无 | 列出可访问地域 |
| `list` | `region` | 合并本地状态和云端实例 |
| `stop` | 无 | 停止本地代理，保留云实例和状态文件 |
| `restart` | `listen_host`、`listen_port`、`ssh_bind_address` | 用状态文件重启本地代理，可调整监听地址、端口和 SSH 出站绑定 |
| `terminate` | `region`（必填）、`instance_id`（必填）、`confirmed`（必填，必须为 `true`） | 终止带 `ManagedBy=tct` 标签的实例 |
| `reap` | `dry_run` | 清理超过 TTL 的实例，`dry_run=true` 时只报告 |
| `down` | `confirmed`（必填，必须为 `true`） | 停止代理、终止实例、删除安全组 |

参数名使用下划线形式。CLI 的 `--max-hourly` 对应 MCP 的 `max_hourly`，`--listen-port` 对应 `listen_port`，以此类推。

类型约定：

- `max_hourly` 用数字，单位元每小时。
- `bandwidth` 用整数，取 1 到 200，省略时用配置值，默认 10。
- `listen_port` 和 `ssh_port` 用整数，取 1 到 65535，默认分别为 1080 和 22。
- `lines` 用整数，取 1 到 10000，默认 200。
- `ttl`、`timeout`、`wait_timeout` 用 Go duration 字符串，例如 `2h`、`30m`、`30s`。
- `no_proxy`、`confirmed`、`accept_new_host_key`、`dry_run`、`apply` 用布尔值。

`up` 不传 `ttl` 时使用配置文件里的 `ttl`。默认配置没有 `ttl`，实例不会自动过期。需要自动回收时显式传 `ttl`。

参数校验：

- `quickstart` 的 `apply` 默认为 `false`，不传时只返回步骤。
- `quickstart` 的 `ttl` 默认 `2h`，用于 `apply=true` 的执行流程。
- `exec` 的 `command` 必填，传空字符串返回 `ARGUMENT_INVALID`。
- `exec` 的 `timeout` 省略时按不限制执行时长处理，传入时按 Go duration 解析；`timeout=0` 允许，格式错误或负数返回 `DURATION_INVALID`。
- `up` 的 `wait_timeout` 按 Go duration 解析并要求大于零，格式错误或非正值返回 `DURATION_INVALID`。
- `max_hourly` 传负数返回 `MAX_HOURLY_INVALID`，`0` 表示不限制。
- `down` 和 `terminate` 不传 `confirmed: true` 返回 `CONFIRMATION_REQUIRED`。
- `terminate` 缺 `region` 或 `instance_id` 返回 `ARGUMENT_INVALID`；目标实例没有 `ManagedBy=tct` 标签返回 `INSTANCE_NOT_MANAGED`；实例开启销毁保护返回 `INSTANCE_PROTECTED`。
- `up` 的 `listen_host` 只接受回环地址，其他值返回 `LISTEN_HOST_INVALID`。
- `up` 的 `bandwidth` 超出 1 到 200 返回 `BANDWIDTH_INVALID`。
- `up` 的 `ssh_port` 超出 1 到 65535 返回 `SSH_PORT_INVALID`；非 22 端口需要同时提供 `image_id` 和 `region`。
- `restart` 的 `listen_host` 只接受回环地址，`listen_port` 超出 1 到 65535 返回 `LISTEN_PORT_INVALID`。
- `logs` 的 `lines` 超出 1 到 10000 返回 `LOG_LINES_INVALID`。
- 工具参数严格解析，出现未定义的字段返回 `ARGUMENT_INVALID`。

`status`、`list` 和 `doctor` 在凭据加载失败时仍返回成功结果并带 `credentials_error`。本地有实例记录时，`status` 保留本地快照，返回 `credentials_error` 和 `cloud.state=UNKNOWN`；本地没有实例记录时返回空快照，不带 `credentials_error`，`cloud.state` 和 `cloud.present` 为 `null`，`cloud.reclaimed` 为 `false`。查到实例时 `cloud.present` 为 `!cloud.reclaimed`，实例状态为 `TERMINATED` 或 `LAUNCH_FAILED` 时 `cloud.present` 为 `false`、`cloud.reclaimed` 为 `true`。

工具成功时同时返回 `structuredContent` 和 `content`。`structuredContent` 是 `data` 对象本身，`content` 是同一份 `data` 的 JSON 文本，不带 `ok` 和 `command` 包装。客户端优先读取 `structuredContent`，不支持结构化字段时再解析 `content`。

工具失败时 `isError` 为 `true`，`structuredContent` 和 `content` 同时返回 `{"ok": false, "error": {"code": "...", "message": "...", "details": {...}, "hint": "..."}}`。`details` 存在时保留完整结构，调用方可以统一读取 `error.details`。

`exec` 远端命令返回非零退出码时，`isError` 为 `true`，文本内容同时带 `error.details` 和顶层 `data`，两者都是完整的执行结果：

```json
{
  "ok": false,
  "error": {
    "code": "REMOTE_COMMAND_FAILED",
    "message": "远程命令退出码为 1。",
    "details": {"exit_code": 1, "stdout": "", "stderr": "ls: cannot access '/nope'\n"}
  },
  "data": {"exit_code": 1, "stdout": "", "stderr": "ls: cannot access '/nope'\n"}
}
```

上述失败对象同时写入 `structuredContent` 和 `content`，`exec` 远端失败时两者都保留顶层 `data`。

需要改监听端口时，MCP 的 `up` 和 `restart` 工具都接受 `listen_port`，`restart` 还接受 `listen_host` 和 `ssh_bind_address`。已经创建的实例可以直接调用 `restart` 换端口，再调用 `status`。

## 10. 资源

| URI | 内容 |
| --- | --- |
| `tct://status` | 当前实例和代理状态，等价于 `tct status` 的 `data` |
| `tct://commands` | 命令目录，等价于 `tct commands` 的 `data` |
| `tct://state` | 当前实例视图，结构同 `status` 的 `data.instance`，不含密码 |
| `tct://skill` | `tct` 操作手册，Markdown 文本，内容与 `tct skill show` 输出一致 |

资源是只读快照。需要最新数据时重新读取，或调用 `status` 工具。资源处理器失败时，JSON-RPC 响应使用 `-32603`，`error.data.code` 保留业务错误码，例如 `CREDENTIALS_MISSING`。客户端读取 `error.data.code` 决定是否重试或提示用户修复凭据。

`tct://skill` 适合在会话开始时注入操作手册。客户端读取一次就能拿到工作流程、成本约束和错误码处理办法，不必让模型记住这些规则。

## 11. MCP 与 Skill 的选择

MCP 和 Skill 解决不同问题，可以单独使用，也可以同时启用。

| 方式 | 提供什么 | 适合场景 |
| --- | --- | --- |
| MCP | 十五个可直接调用的工具，调用即执行 | 客户端支持 MCP，需要模型创建和销毁资源 |
| Skill | 一份操作手册，模型用 shell 工具执行 `tct COMMAND --json` | 客户端支持 Skill，希望模型按固定流程操作 |
| 两者同时启用 | Skill 提供流程和约束，MCP 提供执行通道 | 长期运行、需要自动创建资源的 Agent |

Skill 安装命令：

```bash
tct skill install --client codex
tct skill install --client claude
tct skill install --project
```

`codex` 写入 `~/.codex/skills/tct/SKILL.md`，`claude` 写入 `~/.claude/skills/tct/SKILL.md`，`agents` 写入当前项目的 `.agents/skills/tct/SKILL.md`。`--project` 写入当前项目的 `.agents/skills/tct/SKILL.md`，并覆盖客户端选择。`--project` 与 `--dest PATH` 只能使用一个。用 `--force` 覆盖已有文件，默认拒绝覆盖。新目录权限为 `0755`，新文件权限为 `0644`。

查看手册内容和安装路径：

```bash
tct skill show
tct skill path --client codex
tct help skill install
```

MCP 客户端读取 `tct://skill` 资源也能拿到同一份手册。手册内容随二进制一起发布，用 `tct skill show --json` 可以得到结构化结果。

## 12. 提示词

| 名称 | 用途 |
| --- | --- |
| `open-cheap-proxy` | 按预算创建代理，验证出口 IP，报告 SOCKS 地址和费用 |
| `diagnose-proxy` | 按 status、logs、doctor 排查故障，用 up、stop、restart、down 恢复或销毁资源 |

在客户端里选择提示词后会带入对应的操作步骤和约束。

`diagnose-proxy` 直接引用实际存在的工具：`status`、`logs`、`doctor`、`up`、`down`、`stop`、`restart`。只停本地代理时调用 `stop`；恢复代理时调用 `restart` 或 `up`；重建实例时调用 `down` 后再调用 `up`。

## 13. 调试

手动跑一次握手，确认服务能启动。服务支持协议版本 `2024-11-05`、`2025-03-26`、`2025-06-18`、`2025-11-25`，客户端传入受支持版本时回显该版本；未提供版本或传入其他版本时返回 `2025-11-25`。

```bash
printf '%s\n' '{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-11-25","capabilities":{},"clientInfo":{"name":"manual","version":"1"}}}' '{"jsonrpc":"2.0","method":"notifications/initialized"}' '{"jsonrpc":"2.0","id":2,"method":"tools/list"}' | tct mcp
```

stdout 只有两行响应：`initialize` 的结果含 `serverInfo` 和 `capabilities`，`tools/list` 返回十五个工具。`notifications/initialized` 是通知，不回包。只发 `initialize` 时服务会等后续输入，用 `Ctrl+C` 结束。

`tct mcp` 要求客户端先完成 `initialize`。未初始化时调用 `tools/list`、`tools/call`、`resources/read` 或 `prompts/get` 会收到错误码 `-32003` 和提示 `MCP 会话尚未初始化`。`initialize` 与 `ping` 不受此限制。

核对工具名：

```bash
printf '%s\n' '{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-11-25","capabilities":{},"clientInfo":{"name":"manual","version":"1"}}}' '{"jsonrpc":"2.0","method":"notifications/initialized"}' '{"jsonrpc":"2.0","id":2,"method":"tools/list"}' | tct mcp | tail -1 | jq -r '.result.tools[].name'
```

输出十五个名字：`quickstart`、`plan`、`up`、`status`、`exec`、`check`、`logs`、`doctor`、`regions`、`list`、`stop`、`restart`、`terminate`、`reap`、`down`。

读取 `tct://skill` 可以得到操作手册，内容与 `tct skill show` 一致：

```bash
printf '%s\n' '{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-11-25","capabilities":{},"clientInfo":{"name":"manual","version":"1"}}}' '{"jsonrpc":"2.0","method":"notifications/initialized"}' '{"jsonrpc":"2.0","id":2,"method":"resources/read","params":{"uri":"tct://skill"}}' | tct mcp | tail -1 | jq -r '.result.contents[0].text' | head -20
```

查看客户端日志：

- Codex：查看 `~/.codex/log/` 下的最新日志。
- Claude Desktop：菜单里的开发者工具和日志目录。
- Cursor：输出面板选择 MCP 通道。
- VS Code：命令面板执行 `MCP: Show Server Logs`。

## 14. 故障排查

客户端显示服务启动失败时，先在终端验证：

```bash
which tct
tct doctor
test -n "$TENCENTCLOUD_SECRET_ID" && echo "TENCENTCLOUD_SECRET_ID 已设置"
```

常见原因：

- 客户端找不到 `tct`：改用绝对路径。
- 凭据缺失：MCP 进程不读取交互式 shell 的别名和未导出的变量。用 `tct init` 写入文件，或在客户端配置的 `env` 里设置 `TENCENTCLOUD_SECRET_ID`、`TENCENTCLOUD_SECRET_KEY` 和临时凭据需要的 `TENCENTCLOUD_SESSION_TOKEN`。
- macOS 和 Linux 上，配置目录、凭据目录或状态目录权限错误时运行 `chmod 700` 修正对应目录，配置文件或凭据文件权限错误时运行 `chmod 600` 修正对应文件。Windows 上文件继承目录 ACL。
- 端口被占用：调用 `up` 或 `restart` 时显式传 `listen_port`，或把 `config.json` 的 `listen_port` 改成空闲端口。已创建的实例可以直接调用 `restart` 换端口，再调用 `status`。
- 服务无响应：检查客户端是否把 stderr 当协议输出，`tct mcp` 只往 stdout 写协议消息。

状态目录不一致时，先确认客户端实际使用的路径：

```bash
tct mcp --state-dir /Users/you/.local/state/tct --print-config codex
```

输出的 `args` 里带 `--state-dir`，就是这个进程读写的目录。客户端配置和这里不一致会出现「工具查不到实例」。

需要机器可读的客户端配置时加 `--json`：

```bash
tct mcp --print-config codex --json
```

输出 `data.client`、`data.config` 和 `data.snippet`。`data.config` 包含 `transport`、`command`、`args`，其中的路径已转成绝对路径，Agent 可以直接写入客户端配置。`claude-code` 客户端不返回 `snippet`，把安装命令放在 `data.install_command`。

## 15. 安全边界

- MCP 进程继承启动它的用户凭据，能力等于该用户直接运行 `tct`。
- 工具可以创建和销毁云资源，客户端应限制可调用的工具集合。
- SOCKS5 只监听回环地址，其他机器无法直接使用。代理只支持 TCP CONNECT，默认最多 128 个并发连接，连接空闲 10 分钟后关闭。Linux 上代理校验本地 TCP 对端 UID 与当前用户一致；macOS 和 Windows 内核对 TCP 套接字不提供对端凭证，依靠回环绑定限制访问范围。
- 状态文件含实例密码，macOS 和 Linux 上权限为 `0600`，Windows 上继承目录 ACL，不要通过资源接口外传。
- 在 Agent 侧强制 `ttl` 和结束时的 `down`。`up` 不传 `ttl` 时实例不会自动过期。
