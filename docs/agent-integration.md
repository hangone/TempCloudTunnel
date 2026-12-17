# Agent 集成契约

适用读者：编写 CLI Agent、自动化脚本或 MCP 客户端的开发者。

完成目标：让 Agent 稳定调用 `tct`，正确解析 JSON，按错误码恢复，控制成本，并在超时和中断后保持资源状态可控。

## 1. 调用契约

`tct` 的默认输出模式是 `auto`。stdout 是终端时输出中文表格和状态面板，stdout 是管道或文件时输出 JSON。终端输出服务人类阅读，Agent 读取结果时显式加 `--json`，让输出不依赖进程的 stdout 类型。

优先级从高到低：

1. 命令行参数 `--json` 或 `--text`。
2. 全局选项 `--output auto|text|json`。
3. 配置文件里的 `output`，取值为 `auto`、`text` 或 `json`。
4. `auto` 判断：终端输出中文表格和面板，管道和文件输出 JSON。

`--json` 和 `--text` 同时出现返回 `ARGUMENT_INVALID`，退出码 `2`。`--output` 取值不是 `auto`、`text`、`json` 时返回 `CONFIG_VALUE_INVALID`，退出码 `2`。管理命令和交互命令遵守这套优先级。`completion` 自己解析参数，只接受 `--text`、`--json`、`--help` 和 `-h`，其他参数（包括 `--config`、`--state-dir`、`--credentials`、`--output`）返回 `ARGUMENT_INVALID`；shell 取值支持 `bash`、`zsh`、`fish`、`powershell`、`pwsh`。`mcp` 自己解析参数，接受 `--config`、`--state-dir`、`--credentials`、`--print-config`、`--text` 和 `--json`，`--output` 返回 `ARGUMENT_INVALID`，`mcp --print-config --json` 返回结构化配置。`--print-config CLIENT` 接受 `codex`、`claude`、`claude-code`、`claude-desktop`（别名 `claude_desktop`）、`cursor`、`vscode`（别名 `vs-code`）。

Agent 调用管理命令时统一加 `--json`。管理命令包括 `quickstart`、`init`、`plan`、`up`、`status`、`list`、`stop`、`restart`、`down`、`terminate`、`reap`、`check`、`logs`、`doctor`、`regions`、`config`、`commands` 和 `skill`。加 `--json` 后每个命令输出单个 JSON 文档，退出后不再输出其他内容。

`tui` 交互面板要求 stdin 和 stdout 都连接终端，重定向时返回 `INTERACTIVE_TERMINAL_REQUIRED`，退出码 `1`。Agent 调用 `tct tui --json` 或 `tct tui --output json` 读取快照，返回 `data.ready`、`data.hints`、`data.status`、`data.config_path`、`data.state_dir`、`data.credentials` 和 `data.actions`。`data.status` 包含 `instance`、`proxy`、`cloud`、`socks_url`、`watchdog`，结构同 `tct status --json` 的 `data`。

输出格式固定的命令：

- `env` 默认输出 shell 脚本，供 `eval` 使用；显式加 `--json` 返回 `data.shell`、`data.socks_url`、`data.variables` 和 `data.script`，`data.variables` 含八个代理变量。`--output` 不改变脚本输出。
- `completion` 自己解析参数，默认输出补全脚本；加 `--json` 返回 `data.shell` 和 `data.script`。它只接受 `--text`、`--json`、`--help` 和 `-h`。
- `help` 始终输出人类文本。`guide` 默认输出教程文本，显式加 `--json` 返回 `data.topic` 和 `data.content`；`--output` 不改变文本输出。Agent 需要命令清单时调用 `tct commands --json`。
- `skill show` 默认输出 SKILL.md 正文，显式加 `--json` 返回 `data.action`、`data.name` 和 `data.content`；`--output` 不改变文本输出。`skill path` 和 `skill install` 支持常规 JSON 输出。
- `mcp` 服务模式始终输出 JSON-RPC，加 `--text` 不改变协议输出。
- `shell` 直接连接交互式终端。
- `tui` 直接进入交互式面板，加 `--json` 或 `--output json` 时输出一次面板状态快照。

终端里的中文文本只服务人类。Agent 解析输出时加 `--json`，不要依赖 TTY 判断，也不要解析中文文本或 `message` 字段。

成功响应：

```json
{
  "ok": true,
  "command": "up",
  "data": {},
  "generated_at": "2026-12-13T02:00:00Z"
}
```

失败响应：

```json
{
  "ok": false,
  "command": "plan",
  "error": {
    "code": "NO_SELLABLE_CANDIDATE",
    "message": "没有符合条件的可售抢占式实例。",
    "details": {
      "query_errors": []
    },
    "hint": "放宽 --max-hourly，或去掉 --region 和 --instance-type 后重试 tct plan。"
  },
  "generated_at": "2026-12-13T02:00:00Z"
}
```

字段含义：

- `ok`：布尔值，唯一可靠的成功标志。
- `command`：产生结果的命令名。
- `data`：命令结果，结构随命令变化。
- `error.code`：稳定错误码，供程序分支。
- `error.message`：面向人的说明，可以展示给用户。
- `error.details`：结构化补充信息，可能缺失。
- `error.hint`：修复建议，可能缺失。
- `generated_at`：UTC 时间，RFC 3339 格式。

Agent 的判断顺序：先看进程退出码，再看 `ok`，最后读 `error.code`。不要解析 `message` 做逻辑判断。

特殊输出命令加 `--json` 后遵守 JSON 契约：`completion SHELL --json` 返回 `data.shell` 和 `data.script`。`mcp --print-config CLIENT --json` 返回 `data.client` 和 `data.config`，`data.config` 含 `transport`、`command`、`args`，其中的路径已转成绝对路径。客户端名称支持 `codex`、`claude`、`claude-code`、`claude-desktop`（别名 `claude_desktop`）、`cursor`、`vscode`（别名 `vs-code`），其中 `claude-desktop` 输出 `claude` 配置，`vs-code` 输出 `vscode` 配置。`codex`、`claude`、`cursor`、`vscode` 另带 `data.snippet` 文本；`claude-code` 不带 `snippet`，改用 `data.install_command` 给出安装命令。`help` 属于人类阅读界面，成功时输出文本；它接受 `--json` 和 `--text` 并输出同样的帮助文本，报错时 `--text` 输出人类可读错误，需要机器可读参数时调用 `tct commands --json`。

`status`、`list` 和 `doctor` 在凭据加载失败时仍返回成功结果，并带 `data.credentials_error`。本地有实例记录时，`status` 保留本地快照并返回 `data.credentials_error`，`data.cloud.state` 为 `UNKNOWN`，`data.cloud.error` 写明没有查询云端的原因；本地没有实例记录时，`status` 返回空快照，不带 `data.credentials_error`，`data.cloud.state` 和 `data.cloud.present` 为 `null`，`data.cloud.reclaimed` 为 `false`。本地有实例时 `data.instance` 含实例、TTL 和到期时间，本地没有实例时 `data.instance` 为 `null`。查到实例时 `data.cloud.present` 为 `!data.cloud.reclaimed`，实例状态为 `TERMINATED` 或 `LAUNCH_FAILED` 时 `data.cloud.present` 为 `false`、`data.cloud.reclaimed` 为 `true`。`list` 在 `data.cloud_error` 写明云端未查询的原因。`status` 读取代理状态文件失败时另带 `data.proxy_error`，`data.proxy.state` 为 `unknown`，`data.proxy.last_error` 保留失败原因。这些字段表示结果只覆盖本地快照，Agent 先修复凭据再判断云端状态。

`status` 的 `data.cloud` 和 `list` 的 `data.instances[]` 带云端明细字段：`zone`、`instance_type`、`instance_charge_type`、`restrict_state`、`disable_api_termination`、`latest_operation`、`latest_operation_state`、`security_group_ids`、`ipv6_addresses`、`run_id`、`managed_by` 和 `tags`。字段为空的条目会被省略。

## 2. 退出码

| 退出码 | 含义 | Agent 动作 |
| --- | --- | --- |
| `0` | 成功 | 读取 `data` 继续流程 |
| `1` | 运行错误，如凭据、权限、云端、网络、状态问题 | 读 `error.code`，按错误码分支处理或上报用户 |
| `2` | 参数错误，如未知命令、缺少参数、取值非法 | 修正命令行参数后重试 |

`exec` 是例外：远端命令退出码非零时，进程使用远端退出码结束。JSON 里 `ok` 为 `false`，`error.code` 为 `REMOTE_COMMAND_FAILED`，执行结果放在 `error.details`，包含 `exit_code`、`stdout`、`stderr`、`instance_id`、`ssh_host`、`ssh_user`、`command`、`duration_seconds`。

```json
{
  "ok": false,
  "command": "exec",
  "error": {
    "code": "REMOTE_COMMAND_FAILED",
    "message": "远程命令退出码为 3。",
    "details": {
      "exit_code": 3,
      "stdout": "",
      "stderr": "cat: /nope: No such file or directory\n",
      "instance_id": "ins-xxxxxxxx",
      "ssh_host": "203.0.113.10",
      "ssh_user": "ubuntu",
      "command": "'cat' '/nope'",
      "duration_seconds": 1
    }
  },
  "generated_at": "2026-12-13T02:00:00Z"
}
```

读取远端退出码用 `error.details.exit_code`。`REMOTE_COMMAND_FAILED`、`REMOTE_COMMAND_TIMEOUT` 和 `SSH_EXEC_FAILED` 都使用同一执行结果结构，包含 `exit_code`、`stdout`、`stderr`、`instance_id`、`ssh_host`、`ssh_user`、`command` 和 `duration_seconds`；`REMOTE_COMMAND_TIMEOUT` 另带 `timed_out: true`。加 `--stream` 时输出直接写入终端，详情中的 `stdout` 和 `stderr` 为空，`exit_code` 仍保留远端退出码。

`exec` 超时返回 `REMOTE_COMMAND_TIMEOUT`，`error.details` 带 `timed_out: true`、`exit_code`、`stdout`、`stderr`、`duration_seconds`、`command`、`instance_id`、`ssh_host` 和 `ssh_user`，保留超时前已经产生的输出；加 `--stream` 时 `stdout`、`stderr` 为空，输出已实时写入终端。文本模式同样展示超时标记、耗时、退出码和部分标准输出。

凭据来源包括环境变量 `TENCENTCLOUD_SECRET_ID`、`TENCENTCLOUD_SECRET_KEY` 和可选的 `TENCENTCLOUD_SESSION_TOKEN`（也接受 `TENCENTCLOUD_TOKEN`），以及 `credentials.json` 中的 `SecretId`、`SecretKey` 和可选 `Token` 字段。`tct init --token` 把临时凭据 Token 写入文件。

## 3. 错误码

凭据、配置和状态的权限错误码在 macOS 和 Linux 上返回；Windows 上跳过 POSIX 权限位检查，文件继承目录 ACL。

### 凭据与配置

| 错误码 | 含义 | 处理方式 |
| --- | --- | --- |
| `CREDENTIALS_MISSING` | 环境变量和凭据文件都没有找到 | 运行 `tct init`，或设置 `TENCENTCLOUD_SECRET_ID` 和 `TENCENTCLOUD_SECRET_KEY`，临时凭据另设 `TENCENTCLOUD_SESSION_TOKEN` |
| `CREDENTIAL_VERIFY_FAILED` | `init` 调用 `DescribeRegions` 验证失败 | 检查密钥和子账号的 `cvm:DescribeRegions` 权限 |
| `CREDENTIAL_FILE_EXISTS` | 凭据文件已存在，没有加 `--force` | 加 `--force` 覆盖 |
| `CREDENTIAL_FILE_PERMISSIONS` | 凭据文件权限不是 `0600` | 运行 `chmod 600` 修正 |
| `CREDENTIAL_FILE_UNREADABLE` | 凭据文件存在但读不了 | 检查路径和文件权限 |
| `CREDENTIAL_FILE_INVALID` | 凭据文件不是合法 JSON | 用 `tct init --force` 重写 |
| `CREDENTIAL_FILE_NOT_REGULAR` | 凭据路径是目录或特殊文件 | 换成普通 JSON 文件 |
| `CREDENTIAL_FIELDS_MISSING` | 缺少 SecretId 或 SecretKey | 补齐字段后重试 |
| `CREDENTIAL_PATH_INVALID` | `--credentials` 或 `TCT_CRED` 路径无法展开 | 使用绝对路径 |
| `INIT_INPUT_FAILED` | 交互读取 SecretId 或 SecretKey 失败 | 改用 `--secret-id`、`--secret-key`、`--non-interactive` |
| `CLOUD_CLIENT_FAILED` | 腾讯云客户端初始化失败 | 检查凭据格式 |
| `CONFIG_KEY_UNKNOWN` | `tct config` 的键不存在 | 运行 `tct config show` 查看可用键 |
| `CONFIG_VALUE_INVALID` | `tct config set` 的值或 `--output` 取值格式错误 | 修正取值，例如 `max_hourly 0.08`，`--output text` |
| `CONFIG_ACTION_REQUIRED` | `tct config` 没有给动作 | 使用 `path`、`show`、`get`、`set`、`init` |
| `CONFIG_ACTION_UNKNOWN` | `tct config` 收到未知动作 | 使用 `path`、`show`、`get`、`set`、`init` |
| `CONFIG_ERROR` | 配置操作出现未归类错误 | 运行 `tct config show`，或删除配置后执行 `tct config init` |
| `CONFIG_FILE_PERMISSIONS` | 配置文件权限宽于 `0600` | 运行 `chmod 600` 修正 |
| `CONFIG_DIRECTORY_PERMISSIONS` | 配置目录权限宽于 `0700`，读取和保存配置直接拒绝 | 运行 `chmod 700` 修正配置目录 |
| `CONFIG_DIRECTORY_PERMISSIONS_FAILED` | 配置目录权限无法设置 | 运行 `chmod 700` 修正配置目录后重试 |
| `CONFIG_FILE_NOT_REGULAR` | 配置文件路径是符号链接、目录或特殊文件 | 换成普通 JSON 文件，符号链接改用目标文件的真实路径 |
| `CONFIG_JSON_INVALID` | 配置文件不是合法 JSON | 修正 JSON，或删除后执行 `tct config init` |
| `CONFIG_VERSION_UNSUPPORTED` | 配置文件版本不受支持 | 删除后执行 `tct config init` |
| `CREDENTIAL_DIR_PERMISSIONS` | 凭据目录权限宽于 `0700`，加载凭据直接拒绝 | 运行 `chmod 700` 修正凭据目录 |
| `CREDENTIAL_DIR_PERMISSIONS_FAILED` | `tct init` 写入凭据时已有凭据目录权限宽于 `0700`，或目录权限无法设置 | 运行 `chmod 700` 修正凭据目录后重试 |

配置文件里 `region` 匹配 `^[a-z0-9]+(?:-[a-z0-9]+)*$`，空值允许；`name` 加 `TempCloudTunnel-` 前缀后最长 128 字节；`bandwidth_mbps` 取 1 到 200。macOS 和 Linux 上，配置目录和凭据目录权限必须为 `0700`，配置文件和凭据文件权限必须为 `0600`。

### 地域与机型

| 错误码 | 含义 | 处理方式 |
| --- | --- | --- |
| `REGIONS_QUERY_FAILED` | 地域列表查询失败 | 检查网络和权限，重试 |
| `REGION_UNAVAILABLE` | 账号无权访问指定地域 | 换地域，或给子账号加权限 |
| `REGION_SCAN_FAILED` | 整体扫描失败（没有可扫描地域或扫描上下文取消）；单地域失败写入 `details.query_errors`，条目错误码同为 `REGION_SCAN_FAILED` | 重试，或加 `--region` 缩小扫描范围；单地域失败查看 `details.query_errors` |
| `REGION_SCAN_INCOMPLETE` | 部分地域查询失败，结果不完整 | 稍后重试，或加 `--region` 缩小范围 |
| `NO_SELLABLE_CANDIDATE` | 筛选条件下没有可售 SPOTPAID 机型 | 放宽 `--max-hourly`，去掉 `--zone` 或 `--instance-type` |
| `IMAGE_INCOMPATIBLE` | 指定镜像与可售机型都不兼容 | 去掉 `--image-id`，让工具自动选 Ubuntu |
| `IMAGE_ID_REQUIRES_REGION` | 用了 `--image-id` 却没有 `--region` | 补上 `--region` |
| `ZONE_REQUIRES_REGION` | 用了 `--zone` 却没有 `--region` | 补上 `--region` |
| `SECURITY_GROUP_REQUIRES_REGION` | 用了 `--security-group-id` 却没有 `--region` | 补上 `--region` |
| `MAX_HOURLY_INVALID` | 价格上限为负数、`NaN` 或 `Inf`；非数字输入返回 `ARGUMENT_INVALID` | 传大于等于 0 的有限十进制数，`0` 表示不限制 |
| `BANDWIDTH_INVALID` | 带宽超出 1 到 200 | 换成范围内的整数 |
| `SSH_PORT_INVALID` | SSH 端口超出 1 到 65535 | 换一个端口 |
| `SOURCE_IP_UNRESOLVED` | 使用 `auto` 时无法确定本机公网 IPv4 | 用 `--ssh-source` 手动指定 IPv4 或 CIDR，或使用默认的 `0.0.0.0/0` |
| `SOURCE_IP_INVALID` | `--ssh-source` 取值格式错误 | 使用 `auto`、IPv4 地址或 CIDR |
| `SOURCE_IP_NOT_IPV4` | `--ssh-source` 不是 IPv4 地址或网段 | 使用 IPv4 地址或 CIDR |
| `SSH_PORT_REQUIRES_CUSTOM_IMAGE` | 修改了 SSH 端口但没有自定义镜像 | 官方 Ubuntu 镜像使用 22 端口，或提供 `--image-id` 和 `--region` |
| `DURATION_INVALID` | 时间参数不大于零或不合法：`--wait-timeout <= 0`、负数 `--timeout`，以及 MCP 中格式错误或非法的 `timeout`/`wait_timeout` | 使用 `30s`、`5m`、`2h` 这类写法并传正值；CLI `--timeout` 格式错误返回 `ARGUMENT_INVALID`，`--timeout 0` 允许（`check` 使用默认 15 秒） |

### 实例创建

| 错误码 | 含义 | 处理方式 |
| --- | --- | --- |
| `INSTANCE_CREATE_FAILED` | 创建接口返回失败 | 看 `details` 里的云 API 错误，换地域或机型 |
| `INSTANCE_CREATE_UNCERTAIN` | 创建请求结果未知 | 运行 `tct status` 或 `tct down`，工具按 `TCTRunID` 核对 |
| `INSTANCE_QUERY_FAILED` | 查询实例状态失败 | 重试 `status` |
| `INSTANCE_QUERY_UNCONFIRMED` | 腾讯云没有返回实例记录，状态无法确认 | 保留本地状态，检查网络和凭据后重试 `tct terminate` 或 `tct down` |
| `INSTANCE_READY_FAILED` | 实例在等待窗口内没有拿到公网 IP；等待超时且实例处于非终态时保留实例并带 `details.instance_preserved: true`，`LAUNCH_FAILED`、`TERMINATED` 或云端不存在时清理实例和安全组，清理失败带 `details.cleanup_error` | 查看 `details.instance_preserved` 判断实例是否保留；保留时运行 `tct status` 查看状态，`tct restart` 重试，或 `tct down` 清理 |
| `INSTANCE_NOT_READY` | 实例仍在启动 | 等待后重试 `tct up`，或查看 `tct status` |
| `INSTANCE_NO_PUBLIC_IP` | 实例没有分配到公网 IP | 换可用区重试 |
| `INSTANCE_PASSWORD_MISSING` | 状态记录缺少登录密码 | 执行 `tct down` 后重新 `up` |
| `INSTANCE_CLEANUP_FAILED` | 失败后清理实例也失败 | 用 `tct list` 找 orphan，再 `tct terminate` |
| `INSTANCE_TERMINATE_UNCONFIRMED` | 终止请求已发出，状态未确认 | 用 `tct status` 和 `tct down` 继续核对 |
| `INSTANCE_NOT_MANAGED` | 目标实例没有 `ManagedBy=tct` 标签，本地状态匹配也要求该标签 | 先 `tct list` 核对实例 ID |
| `INSTANCE_PROTECTED` | 实例开启了销毁保护，无法终止 | 在腾讯云控制台关闭销毁保护，或等保护过期后重试 `tct down` 或 `tct terminate` |
| `INSTANCE_RESTRICTED` | 实例处于受限状态 | 查看腾讯云控制台中的限制说明，恢复后再运行 `tct up` |
| `INSTANCE_OPERATION_FAILED` | 实例最近一次操作失败 | 查看腾讯云控制台的操作记录，再重试 `tct up` |
| `INSTANCE_NAME_TOO_LONG` | 实例名称加 `TempCloudTunnel-` 前缀后超过 128 字节 | 缩短 `--name` |
| `SECURITY_GROUP_DELETE_FAILED` | 安全组删除失败 | 等实例彻底终止后重试 `tct down` |
| `PENDING_RUNS_AMBIGUOUS` | 存在多条待确认创建记录 | 按 `details.run_ids` 核对云资源，清理后重试 |
| `PENDING_RUN_QUERY_FAILED` | 无法核对待确认创建记录 | 检查网络和凭据，重试 `tct status` |

### 代理与 SSH

| 错误码 | 含义 | 处理方式 |
| --- | --- | --- |
| `PROXY_START_FAILED` | 本地 SOCKS5 进程启动失败或 SSH 等待超时 | 实例已保留；看 `tct logs`，修复后运行 `tct restart`，或 `tct down` 清理 |
| `PROXY_STOP_FAILED` | 停止代理失败 | 重试 `tct down` |
| `PROXY_STOP_TIMEOUT` | 代理进程没有在时限内退出 | 手动结束进程后重试 |
| `PROXY_PID_UNVERIFIED` | 状态里的 PID 与进程不匹配 | 执行 `tct stop` 清理状态 |
| `PROXY_CHECK_FAILED` | `tct check` 通过代理请求失败 | 运行 `tct restart`，确认代理由本工具启动 |
| `PROXY_NOT_RUNNING` | 需要代理的操作发现代理未运行 | 运行 `tct up` 或 `tct restart` |
| `LISTEN_HOST_INVALID` | 监听地址非法 | 改用 `127.0.0.1` 或 `::1` |
| `LISTEN_PORT_INVALID` | 监听端口超出 1 到 65535 | 换一个端口 |
| `SSH_CONNECT_FAILED` | SSH 连接失败或等待 SSH 就绪超时 | 实例已保留；检查安全组和实例状态，运行 `tct restart`，或 `tct down` 清理 |
| `SSH_EXEC_FAILED` | SSH 请求执行失败 | 看 `details.stderr`，确认远端命令 |
| `SSH_SESSION_FAILED` | SSH 会话建立失败 | 重试，必要时 `down` 后重建 |

### 状态与参数

| 错误码 | 含义 | 处理方式 |
| --- | --- | --- |
| `STATE_BUSY` | 状态目录被另一个进程占用 | 等另一个 `tct` 操作结束后重试，锁由 `flock` 自动释放 |
| `STATE_MISSING` | 没有实例状态 | 先运行 `tct up` |
| `STATE_INCOMPLETE` | 状态文件缺少关键字段 | `tct down` 后重建 |
| `STATE_INVALID` | 状态文件结构错误 | 备份后删除状态文件 |
| `STATE_PERMISSIONS_INSECURE` | 状态文件权限不是 `0600` | `chmod 600` 状态文件 |
| `STATE_DIR_PERMISSIONS_FAILED` | 状态目录权限宽于 `0700` 或无法设置，写状态的命令直接拒绝 | `chmod 700` 状态目录 |
| `STATE_DIR_INVALID` | 状态目录路径不是目录 | 换一个可写目录，或删除同名文件 |
| `STATE_WRITE_FAILED` | 状态文件写入失败 | 检查状态目录磁盘空间和权限 |
| `LOG_TOO_LARGE` | 代理日志超过读取上限 | 清理或截断 `proxy.log` 后重试 |
| `LOG_LINES_INVALID` | `--lines` 或 MCP `lines` 超出 1 到 10000 | 传范围内的整数 |
| `ARGUMENT_INVALID` | 命令或参数错误，也用于顶层未知命令 | 修正命令行 |
| `REMOTE_COMMAND_REQUIRED` | `exec` 没有给命令 | 在 `--` 后写命令 |
| `REMOTE_COMMAND_FAILED` | 远端命令退出码非零 | 读 `error.details.exit_code`、`stdout`、`stderr` |
| `REMOTE_COMMAND_TIMEOUT` | 远端命令超过 `--timeout` | 提高 `--timeout`，或把长任务放到 `nohup` |
| `TTL_INVALID` | `--ttl` 格式无效 | 使用 `30m`、`2h`、`8h` 这类写法 |
| `CONFIRMATION_REQUIRED` | 破坏性操作缺少确认 | CLI 加 `--yes`，MCP 传 `confirmed: true` |
| `INTERACTIVE_TERMINAL_REQUIRED` | `tct shell` 或 `tct tui` 不在终端里运行 | 脚本改用 `tct exec -- COMMAND`，面板状态改用 `tct tui --json` |
| `QUICKSTART_NOT_READY` | `quickstart --yes` 的环境检查没有通过 | 按 `error.details.doctor` 修复后重试，实例尚未创建 |
| `QUICKSTART_FAILED` | `quickstart --yes` 的某个步骤失败 | 按 `error.details.steps` 里失败的步骤单独处理 |
| `INTERNAL_ERROR` | 未归类的内部错误 | 记录完整输出并上报 |

错误码以实际 JSON 响应和 `tct guide troubleshooting` 为准。

## 4. 输出模式配置

配置文件里的 `output` 键控制默认模式，全局选项 `--output` 在单次调用里覆盖它：

```bash
tct config set output auto
tct config get output
tct status --output json
tct status --output text
```

三个取值的含义：

- `auto`：stdout 是终端时输出中文表格和状态面板，管道或文件输出 JSON。这是默认值。
- `text`：始终输出中文表格和状态面板，适合有人值守的机器。
- `json`：始终输出 JSON，适合无人值守的机器。

选项优先级：`--json` 和 `--text` 最高，其次是 `--output`，再次是配置文件 `output`，最后是 `auto` 判断。

人类交互界面：

- `tct tui` 打开交互式控制面板，显示实例、代理、云端状态、SOCKS URL、到期时间和快捷动作，需要 stdin 和 stdout 都连接终端。
- `tct status` 输出中文状态面板，`tct plan`、`tct list` 和 `tct doctor` 输出中文表格，接入管道时按 `auto` 规则输出 JSON。
- Agent 不使用 `tui`。需要面板数据时调用 `tct tui --json`，拿到的 `data.status` 和 `tct status --json` 的 `data` 同构。

`tui` 只把显式 `--json` 或 `--output json` 当作快照请求。配置文件里的 `output=json` 不会让 `tct tui` 变成快照，终端里仍然打开面板。

Agent 不依赖配置文件取值，每次调用都加 `--json`。同一份脚本在配置不同的机器上得到同样的输出。

加 `--text` 后失败说明写到 stdout，依次输出「出错了」「下一步」「错误码」，随后可能附带远端执行详情或清理详情。加 `--json` 后失败说明是一个 JSON 文档，同样在 stdout。Agent 读取 stdout，把返回的文档当唯一结果。

## 5. 命令目录

`tct commands --json` 输出机器可读的命令清单，包含每个命令的参数、默认值、示例、子命令和 MCP 能力：

```bash
tct commands --json
```

输出结构。顶层 `data` 有九个键：`name`、`version`、`description`、`commands`、`subcommands`、`global_flags`、`exit_codes`、`output`、`mcp`。下面省略 `commands` 里的其他条目，`up` 的 `flags` 也只保留一部分：

```json
{
  "ok": true,
  "command": "commands",
  "data": {
    "name": "tct",
    "version": "0.3.1",
    "description": "腾讯云抢占式 CVM 低价 SOCKS5 代理工具",
    "global_flags": [
      {"name": "config", "value": "PATH", "default": "", "description": "配置文件路径"},
      {"name": "state-dir", "value": "PATH", "default": "", "description": "状态目录路径"},
      {"name": "credentials", "value": "PATH", "default": "", "description": "凭据文件路径"},
      {"name": "output", "value": "MODE", "default": "", "description": "输出格式：auto、text、json"},
      {"name": "text", "value": "", "default": "", "description": "强制中文文本输出"},
      {"name": "json", "value": "", "default": "", "description": "强制 JSON 输出"},
      {"name": "help", "short": "h", "value": "", "default": "", "description": "显示命令帮助"},
      {"name": "version", "value": "", "default": "", "description": "显示版本号"}
    ],
    "exit_codes": {
      "0": "成功",
      "1": "运行或业务错误",
      "2": "命令或参数错误"
    },
    "output": {
      "default": "auto",
      "text_flag": "--text",
      "json_flag": "--json",
      "mode_flag": "--output",
      "modes": ["auto", "text", "json"],
      "auto_rule": "stdout 是终端时输出中文表格和状态面板，stdout 是管道或文件时输出 JSON",
      "success_key": "ok",
      "error_key": "error.code"
    },
    "subcommands": {
      "skill": [
        {"name": "show", "description": "把内置 SKILL.md 输出到终端。", "usage": "tct skill show", "examples": ["tct skill show", "tct skill show --json"]},
        {"name": "path", "description": "显示某个客户端的 Skill 安装路径。", "usage": "tct skill path --client codex", "examples": ["tct skill path", "tct skill path --client claude", "tct skill path --project"]},
        {"name": "install", "description": "安装 SKILL.md。默认拒绝覆盖已有文件，加 --force 覆盖。", "usage": "tct skill install --client codex", "examples": ["tct skill install", "tct skill install --client claude", "tct skill install --project", "tct skill install --dest ./skills/tct/SKILL.md"], "flags": [{"name": "client", "value": "CLIENT", "default": "codex", "description": "客户端：codex、claude、agents"}, {"name": "project", "value": "", "default": "", "description": "安装到当前项目的 .agents/skills/tct/SKILL.md"}]}
      ]
    },
    "mcp": {
      "transport": "stdio",
      "command": "tct mcp",
      "tools": ["quickstart", "plan", "up", "status", "exec", "check", "logs", "doctor", "regions", "list", "stop", "restart", "terminate", "reap", "down"],
      "resources": ["tct://status", "tct://commands", "tct://state", "tct://skill"],
      "prompts": ["open-cheap-proxy", "diagnose-proxy"]
    },
    "commands": [
      {
        "name": "up",
        "summary": "创建实例并启动 SOCKS5",
        "usage": "tct up [选项]",
        "description": "复用运行中的实例，或创建新的抢占式实例，建立 SSH 隧道并在本机启动 SOCKS5 代理。",
        "category": "实例",
        "arguments": [],
        "destructive": false,
        "requires_cloud": true,
        "interactive": false,
        "flags": [
          {"name": "region", "value": "REGION", "default": "", "description": "只扫描一个地域"},
          {"name": "ttl", "value": "DURATION", "default": "", "description": "实例存活时间，例如 30m、2h、8h"},
          {"name": "bandwidth", "value": "MBPS", "default": "10", "description": "公网出带宽，单位 Mbps"},
          {"name": "listen-port", "value": "PORT", "default": "1080", "description": "SOCKS5 监听端口"},
          {"name": "dry-run", "value": "", "default": "", "description": "只选择候选机型，不创建资源"}
        ],
        "examples": ["tct up", "tct up --ttl 2h", "tct up --max-hourly 0.08 --listen-port 1080", "tct up --dry-run", "tct up --no-proxy"]
      }
    ]
  },
  "generated_at": "2026-12-13T02:00:00Z"
}
```

字段说明：

- `commands[]` 是数组，每个元素有 `name`、`summary`、`usage`、`description`、`category`、`arguments`、`destructive`、`requires_cloud`、`interactive`、`flags`、`examples`。
- `subcommands` 是对象，键为 `config`、`guide`、`skill`，值为子命令数组。每项有 `name`、`description`、`usage`、`examples`，有独立选项的子命令另带 `flags[]`。
- `flags[]` 的每一项包含 `name`、`value`、`default`、`description`，带短选项时增加 `short` 字段。不带值的布尔选项 `value` 为空字符串。
- `global_flags[]` 使用同样的选项结构，每项都带 `description`。
- `mcp.tools` 直接来自 MCP 注册表，和 `tct mcp` 实际暴露的工具一致。
- `commands[]` 当前有 26 项，包含面向人类的 `tui`。`tui` 的 `interactive` 为 `true`。
- `output` 的键是 `default`、`text_flag`、`json_flag`、`mode_flag`、`modes`、`auto_rule`、`success_key`、`error_key`。

`arguments` 列出位置参数候选。`config`、`completion`、`guide` 和 `help` 用它描述可接受的子操作或枚举值。

命令目录带 `exit_codes`，说明进程退出码的含义。目录里没有错误码表，`error.code` 的取值和含义以实际响应为准，本文第 3 节列出常用错误码。

`requires_cloud` 为 `true` 表示命令的主要路径会访问腾讯云接口。部分命令在缺少数据时只处理本地内容：`status` 和 `list` 在凭据加载失败时返回本地内容并带 `credentials_error`；`down` 在没有状态文件和安全组记录时只清理本地代理；`reap --dry-run` 只读本地状态；`terminate` 只在同时给出 `--region`、`--instance-id` 和 `--yes` 时访问云端。`quickstart` 的目录值为 `false`，默认只显示步骤，加 `--yes` 才访问云端。

参数名使用 CLI 的连字符形式，例如 `--listen-port` 对应字段 `listen-port`。MCP 工具参数使用下划线形式，例如 `listen_port`。

Agent 启动时调用一次，把结果缓存到本次会话，用 `flags` 校验自己生成的命令。需要筛选时用 `jq`：

```bash
tct commands | jq -r '.data.commands[] | select(.requires_cloud) | .name'
```

## 6. 标准工作流

```text
quickstart -> plan -> up -> status/check -> exec -> down
```

每一步的命令和判断：

```bash
tct quickstart --json
tct plan --max-hourly 0.08 --json
tct up --ttl 1h --bandwidth 10 --json
tct status --json
tct check --json
tct exec --json -- uname -a
tct down --json
```

`tct quickstart --json` 只返回步骤，`data.apply` 为 `false`、`data.dry_run` 为 `true`，不访问腾讯云。需要一次完成检查、选型、创建和出口验证时，显式调用 `tct quickstart --yes --json`，其中 `up` 使用 `--ttl`，默认值为 `2h`。

判断规则：

- `plan` 失败且 `error.code` 为 `NO_SELLABLE_CANDIDATE` 时停止，向用户报告候选为空并给出放宽条件。
- `up` 返回 `active: true` 且 `proxy.state` 为 `running` 才继续。
- `status` 返回 `cloud.reclaimed: true` 时停止使用，重新 `up`。
- `exec` 的 `error.details.exit_code` 非零时把 `error.details.stderr` 交给上层判断。
- 无论中间是否失败，结束时执行 `down`。

每步对应的 JSON 字段：

| 步骤 | 判断字段 |
| --- | --- |
| `quickstart` | `data.apply`、`data.dry_run`、`data.steps`；`apply=false` 时只读步骤 |
| `plan` | `data.recommended.hourly`、`data.count`、`data.query_errors`；失败时读 `error.code` |
| `up` | `data.active`、`data.reused`、`data.socks_url`、`data.expires_at`、`data.instance.id` |
| `status` | `data.active`、`data.cloud.reclaimed`、`data.proxy.state` |
| 验证出口 | `data.exit_ip`，来自 `tct check` |
| `exec` | `data.exit_code`；失败时读 `error.details.exit_code` |
| `down` | `data.instance.terminated`、`data.security_group.deleted` |

验证出口时用 `tct check --json` 拿结构化结果：

```bash
tct check --json
```

```json
{
  "ok": true,
  "command": "check",
  "data": {
    "duration_ms": 828,
    "exit_ip": "203.0.113.10",
    "proxy": "127.0.0.1:1080",
    "status_code": 200,
    "url": "https://api.ipify.org"
  },
  "generated_at": "2026-12-13T02:00:00Z"
}
```

`data.exit_ip` 与 `data.instance.ip` 一致时链路正常。

需要把面板状态交给上层界面时，调用 `tct tui --json`。它不启动交互式界面，只返回一次快照：

```bash
tct tui --json
```

`data.ready` 为 `true` 表示当前实例可用且代理正在运行，等同于 `tct status --json` 的 `data.active`。`data.hints` 是给用户看的下一步建议。`data.actions` 是快照动作列表，包含 `n`、`r`、`c`、`s`、`l`、`d`、`q`，每项含 `key`、`label`、`command` 和 `enabled`，`command` 为空表示面板内动作；交互面板另支持 `?`/`h` 查看帮助、`i` 配置凭据、`p` 查价、`u` 恢复代理、`v` 诊断环境、`x` 暂停代理。快照还带 `config_path`、`state_dir`、`credentials` 和 `status`。`data.status` 与 `tct status --json` 的 `data` 同构，Agent 读取其中的 `instance`、`proxy`、`cloud`、`socks_url`、`watchdog` 做判断，读取 `data.hints` 转述给用户。

下面的示例省略了部分动作和部分状态字段：

```json
{
  "ok": true,
  "command": "tui",
  "data": {
    "ready": true,
    "hints": ["在当前终端启用代理：eval \"$(tct env)\""],
    "actions": [
      {"key": "r", "label": "刷新状态", "command": "tct status", "enabled": true},
      {"key": "d", "label": "销毁实例和代理", "command": "tct down", "enabled": true}
    ],
    "config_path": "/Users/you/.config/tct/config.json",
    "state_dir": "/Users/you/.local/state/tct",
    "credentials": {"configured": true, "path": "/Users/you/.config/tct/credentials.json"},
    "status": {
      "active": true,
      "instance": {"id": "ins-xxxxxxxx", "region": "ap-guangzhou"},
      "proxy": {"state": "running", "listen_host": "127.0.0.1", "listen_port": 1080},
      "cloud": {"present": true, "state": "RUNNING", "reclaimed": false},
      "socks_url": "socks5h://127.0.0.1:1080",
      "watchdog": {"enabled": true, "expires_at": "2026-12-13T10:00:00Z"}
    }
  },
  "generated_at": "2026-12-13T02:00:00Z"
}
```

## 7. 成本安全规则

- `tct` 默认不设置 TTL。每次 `up` 都显式传 `--ttl`，按任务长度设置。不传 `--ttl` 的实例不会自动过期，会持续计费到执行 `down`。
- 创建前用 `plan` 确认 `hourly`，超出预算就换地域或停止。
- 任务结束立即 `down`。watchdog 依赖本机进程存活，机器休眠或关机后不会触发。
- 异常退出后先 `tct list`。本地有状态记录时用 `tct reap --dry-run` 检查到期时间，再用 `tct reap` 清理。
- 不并发创建多个实例；状态目录只记录一个实例，并发会触发 `STATE_BUSY`。
- 超时中断后用 `status` 核对云端状态，再决定复用还是销毁。

## 8. 超时与幂等

`up` 在实例创建阶段等待公网 IP 和 SSH 就绪，默认等待 12 分钟，SSH 就绪前每 3 秒重试，可以用 `--wait-timeout 20m` 放宽。等待超时且实例处于非终态时保留实例，错误详情带 `instance_preserved: true`，运行 `tct status` 查看实例状态，运行 `tct restart` 重试启动代理，或运行 `tct down` 清理；实例处于 `LAUNCH_FAILED`、`TERMINATED` 或云端不存在时清理实例和安全组，清理失败带 `details.cleanup_error`。

`up` 幂等：状态文件里的实例在云端仍是 `RUNNING` 时复用，返回 `reused: true`。代理未运行时 `up` 会重新启动本地代理。

`exec` 用 `--timeout 30s` 限制远端命令时长。超时后 SSH 会话关闭，返回 `REMOTE_COMMAND_TIMEOUT`，`error.details` 保留 `timed_out: true` 和超时前的 `stdout`、`stderr`；加 `--stream` 时输出已实时写入终端，详情中的 `stdout`、`stderr` 为空。远端进程可能仍在运行。

`down` 幂等：重复执行会继续清理上次未完成的步骤。状态文件缺失时只清理孤儿安全组。

`terminate` 始终要求目标实例带 `ManagedBy=tct` 标签，本地状态记录匹配同一实例也要求这个标签。腾讯云返回实例创建中时，终止请求每 2 秒重试直到成功或超时（`terminate` 命令总时限 3 分钟，`down` 清理阶段 2 分钟）；开启销毁保护返回 `INSTANCE_PROTECTED`；云端状态为 `TERMINATED`、`TERMINATING` 或查询不到时按已终止处理。

创建请求响应丢失时，`tct` 用 `TCTRunID` 标签核对实例，避免重复创建。Agent 不需要自己实现去重。

## 9. MCP 调用示例

启动 MCP 服务：

```bash
tct mcp
```

客户端先发送 `initialize`，收到结果后发送 `notifications/initialized`，再调用其他方法。未完成初始化的 `tools/list`、`tools/call`、`resources/read`、`prompts/get` 返回 `-32003`，`initialize` 和 `ping` 不受限制。

工具调用示例，JSON-RPC 片段：

```json
{"jsonrpc": "2.0", "id": 1, "method": "tools/call", "params": {"name": "quickstart", "arguments": {"ttl": "1h"}}}
```

```json
{"jsonrpc": "2.0", "id": 2, "method": "tools/call", "params": {"name": "plan", "arguments": {"max_hourly": 0.08}}}
```

```json
{"jsonrpc": "2.0", "id": 3, "method": "tools/call", "params": {"name": "up", "arguments": {"ttl": "1h", "bandwidth": 10}}}
```

```json
{"jsonrpc": "2.0", "id": 4, "method": "tools/call", "params": {"name": "exec", "arguments": {"command": "uname -a", "timeout": "30s"}}}
```

```json
{"jsonrpc": "2.0", "id": 5, "method": "tools/call", "params": {"name": "check", "arguments": {"url": "https://api.ipify.org", "timeout": "15s"}}}
```

```json
{"jsonrpc": "2.0", "id": 6, "method": "tools/call", "params": {"name": "down", "arguments": {"confirmed": true}}}
```

`quickstart` 默认 `apply=false`，只返回步骤，不访问腾讯云；传 `apply=true` 才执行完整流程并创建计费实例。`up` 不传 `ttl` 时使用配置文件里的 `ttl`，默认配置没有过期时间。

工具成功时同时返回 `structuredContent` 和 `content`。`structuredContent` 直接是 `data` 对象，`content` 是 `data` 的 JSON 文本，不带 `ok` 和 `command` 包装。客户端优先读取 `structuredContent`，文本 `content` 作为回退。工具失败时 `isError` 为 `true`，同样返回 `structuredContent` 和 `content`，内容是 `{"ok": false, "error": {...}}`；`exec` 远端失败时同时带顶层 `data`。资源 `tct://status`、`tct://commands`、`tct://state`、`tct://skill` 提供只读快照，资源处理失败时 JSON-RPC `error.data.code` 保留业务错误码。

配置方法见 [mcp.md](mcp.md)。

## 10. Skill 与 MCP 的选择

Skill 是一份操作手册，安装到客户端的 Skill 目录，模型在相关任务里自动读取。MCP 是一组工具，客户端通过 JSON-RPC 调用，操作直接执行。

Agent 的三条入口：

| 入口 | 调用方式 | 适合场景 |
| --- | --- | --- |
| Skill | 客户端读取 `SKILL.md`，模型用 shell 执行 `tct COMMAND --json` | 客户端支持 Skill，需要流程和成本约束 |
| MCP | 客户端调用 15 个 MCP 工具 | 客户端支持 MCP，需要直接创建和销毁资源 |
| CLI | 直接执行 `tct COMMAND --json` | 脚本、CI、临时排查 |

人类入口是 `tct tui` 和默认中文表格，Agent 走上面三条入口，不解析终端界面。

两种接入方式的能力：

- Skill：注入工作流程、成本约束、错误码处理办法。不增加工具，模型用现有的 shell 工具执行 `tct` 命令。
- MCP：暴露 `quickstart`、`plan`、`up`、`status`、`exec`、`check`、`logs`、`doctor`、`regions`、`list`、`stop`、`restart`、`terminate`、`reap`、`down` 十五个工具，调用即执行。
- 同时启用：Skill 提供流程和约束，MCP 提供执行通道。适合长期运行、需要自动创建资源的 Agent。

安装 Skill：

```bash
tct skill install --client codex
tct skill install --client claude
tct skill install --project
```

客户端取值：

- `codex` 写入 `~/.codex/skills/tct/SKILL.md`。
- `claude` 写入 `~/.claude/skills/tct/SKILL.md`。
- `agents` 写入当前项目 `.agents/skills/tct/SKILL.md`。

`--project` 写入当前项目 `.agents/skills/tct/SKILL.md`，覆盖客户端选择。`--project` 与 `--dest PATH` 同时出现时 `show`、`path`、`install` 都返回 `ARGUMENT_INVALID`。`--dest PATH` 指向已有目录或未带扩展名的路径时，写入该目录下的 `SKILL.md`；指向文件时文件名必须是 `SKILL.md`。用 `--force` 覆盖已有文件，默认拒绝覆盖。参数、客户端和路径错误退出码为 `2`；文件已存在（`SKILL_FILE_EXISTS`）或写入失败退出码为 `1`。新目录权限为 `0755`，新文件权限为 `0644`，覆盖已有文件时保留原权限。

查看内容和路径：

```bash
tct skill show
tct skill show --json
tct skill path --client codex
tct skill --client codex path
tct help skill install
```

只读方式：`tct skill show` 把手册打印到终端，与 Skill 文件内容一致。MCP 客户端也可以读取 `tct://skill` 资源。

## 11. 系统提示词模板

把下面这段放进 Agent 的 system prompt：

```text
你通过 tct 管理临时腾讯云抢占式实例。

规则：
1. `tct` 默认不设置 TTL。每次创建实例都显式传 --ttl，按任务长度设置。不传 --ttl 的实例不会自动过期。
2. 工作流固定为 quickstart -> plan -> up -> status/check -> exec -> down。
3. 所有 tct 命令显式加 --json，用 ok 和 error.code 判断结果，不解析 message 和中文文本。
4. 退出码 2 表示参数错误，修正参数后最多重试一次。
5. 退出码 1 时按 error.code 处理：NO_SELLABLE_CANDIDATE 放宽价格或换地域，STATE_BUSY 等待后重试，CREDENTIALS_MISSING 让用户运行 tct init。
6. 任务结束必须执行 tct down。异常退出后先 tct list，本地有状态记录时再用 tct reap。
7. 不把 SecretId、SecretKey、实例密码写进日志或回复。
8. exec 非零退出时读取 error.details.exit_code、stdout、stderr。
9. 代理变量固定为 socks5h://127.0.0.1:1080，不改成 http://。
10. 不调用 tct tui 进入交互界面。需要面板数据时调用 tct tui --json。
```

## 12. 输出处理建议

- 把 stdout 当作单个 JSON 文档，一次性解析。
- stderr 只用于诊断，不作为结果来源。
- `exec --stream` 输出的是原始字节流，不做 JSON 解析。
- 加 `--json` 后输出内容与终端类型无关，脚本在 CI 和本地得到相同结果。
- 日志和状态文件里的密码字段不转发给外部服务。
- 命令清单用 `tct commands --json`，MCP 配置用 `tct mcp --print-config CLIENT --json`。
- 需要面板里的数据时用 `tct tui --json`，读取 `data.status`；不要驱动 `tct tui` 的交互界面。

## 13. 中断与恢复

Agent 被中断或超时后，按下面的顺序核对：

1. `tct status` 读 `data.active`、`data.cloud.present`、`data.proxy.state`。
2. `tct list` 找云端 `ManagedBy=tct` 实例，`orphan: true` 表示本地没有记录。
3. 本地有记录且实例还在运行时，`tct restart` 恢复代理，或 `tct down` 销毁。
4. 本地没有记录但云端有实例时，`tct terminate --region REGION --instance-id ID --yes` 终止。
5. `tct down` 失败后重复执行。它会按 `pending-run-*.json` 和 `security-group-*.json` 继续清理。

`tct down` 成功时字段位于 `data`，失败时同一结构位于 `error.details`。本地没有状态文件时返回 `instance: null`、`security_group: null`，只含 `stopped` 和 `proxy`。返回字段：

| 字段 | 含义 |
| --- | --- |
| `data.stopped` | 本地代理是否原本在运行 |
| `data.proxy` | 代理视图，包含 `state`、`pid`、`listen_host`、`listen_port` 等代理状态字段 |
| `data.instance.id`、`data.instance.region` | 状态文件记录的实例 ID 和地域 |
| `data.instance.status` | 清理结论，取值为 `TERMINATED`、`PROTECTED` 或 `UNCONFIRMED` |
| `data.instance.cloud_state` | 云端返回的实例状态，查询不到时为 `NOT_FOUND`，查询失败时为 `UNKNOWN` |
| `data.instance.state_retained` | 本地状态文件是否保留 |
| `data.instance.present_before_down` | 执行前云端是否还有实例 |
| `data.instance.terminated` | 实例是否已终止 |
| `data.instance.errors` | 云端清理错误列表 |
| `data.security_group.id` | 状态文件记录的安全组 ID |
| `data.security_group.deleted` | 安全组是否已删除 |
| `data.security_group.errors` | 安全组清理错误列表 |
| `data.proxy_stop_error` | 云资源已清理但停止代理失败时的错误信息，可选 |

`data.instance.terminated` 为 `false` 时资源仍在计费。按 `data.instance.errors` 内容处理后重试 `tct down`。
