# TempCloudTunnel

[![CI](https://github.com/hangone/TempCloudTunnel/actions/workflows/ci.yml/badge.svg)](https://github.com/hangone/TempCloudTunnel/actions/workflows/ci.yml)
[![Release](https://img.shields.io/github/v/release/hangone/TempCloudTunnel)](https://github.com/hangone/TempCloudTunnel/releases)
[![License](https://img.shields.io/github/license/hangone/TempCloudTunnel)](LICENSE)

`tct` 是一个单二进制的腾讯云抢占式 CVM 工具。它自动挑选低价的 `SPOTPAID` 实例，创建实例和安全组，建立 SSH 隧道，在本机提供 SOCKS5 代理，并支持交互面板、交互式 shell、一次性远程命令、TTL 自动回收和结构化 JSON 输出。终端里默认显示中文表格和状态面板，接入脚本和 Agent 时输出 JSON。

普通用户在终端运行 `tct tui` 可以打开交互面板，查看环境、凭据、实例、代理、SOCKS URL 和到期时间，并通过快捷键执行创建、检查、shell 和清理。给 AI 使用时，安装 Agent Skill、启动 MCP 服务或给管理命令加 `--json`，拿到稳定结构的数据。

实例默认命名为 `TempCloudTunnel`，所有托管资源带 `ManagedBy=tct` 标签。适合临时出口、远程排障、爬虫出口和由脚本或 AI agent 管理的短生命周期云主机。

## 功能

- 扫描腾讯云地域，筛选可售的抢占式 CVM，按小时价、库存和地域排序。
- 创建 Ubuntu 实例、临时安全组和 SSH 隧道，在本机启动 `socks5h://127.0.0.1:1080`。
- 提供 26 个命令，覆盖交互面板、首次向导、初始化、选型、创建、状态、远程执行、诊断、配置、补全、Skill 和 MCP。
- `tct tui` 打开交互面板，把环境、凭据、实例、代理、SOCKS URL、到期时间和常用动作放在同一屏。
- `tct shell` 进入带 PTY 的交互式远端 shell，同步终端窗口尺寸。
- `tct exec` 执行一次性远端命令，保留远端退出码，支持实时输出和超时。
- `--ttl` 设置实例存活时间，本机 watchdog 到期自动执行回收。
- `tct quickstart` 显示首次使用步骤，`tct quickstart --yes` 一次完成检查、创建和出口验证。
- 管理命令在终端输出中文表格和状态面板，在管道或文件输出 JSON。错误包含修复提示和稳定错误码。
- 内置 MCP stdio 服务，提供 11 个工具、4 个资源和 2 个提示词，可直接接入 Codex、Claude Code、Cursor、VS Code。
- 内置 Agent Skill，`tct skill install --client codex` 一条命令完成安装。
- 记录实例状态、临时安全组和不确定的创建请求，后续命令可以核对并清理。
- 生成 bash、zsh、fish、PowerShell 补全脚本。
- 使用 Go 编译成单个二进制，支持 macOS 和 Linux。

## 安装

需要 Go 1.26 或更高版本：

```bash
git clone https://github.com/hangone/TempCloudTunnel.git
cd TempCloudTunnel
go mod download
go build -o tct ./cmd/tct
./tct --version
```

也可以安装到 Go 的用户二进制目录：

```bash
go install github.com/hangone/TempCloudTunnel/cmd/tct@latest
```

预编译版本发布在 [GitHub Releases](https://github.com/hangone/TempCloudTunnel/releases)。下载对应平台的文件后执行：

```bash
chmod +x tct_darwin_arm64
xattr -d com.apple.quarantine tct_darwin_arm64
sudo mv tct_darwin_arm64 /usr/local/bin/tct
tct --help
```

Release 提供四个二进制：

| 平台 | 文件名 |
| --- | --- |
| macOS Apple Silicon | `tct_darwin_arm64` |
| macOS Intel | `tct_darwin_amd64` |
| Linux x86_64 | `tct_linux_amd64` |
| Linux ARM64 | `tct_linux_arm64` |

每个文件附带同名 `.sha256`，下载后先校验：

```bash
shasum -a 256 -c tct_darwin_arm64.sha256
```

Linux 上用 `sha256sum -c tct_linux_amd64.sha256`。

macOS 会给下载的二进制加上 quarantine 属性，首次运行被 Gatekeeper 拦截时执行 `xattr -d com.apple.quarantine /usr/local/bin/tct`。Linux 直接运行上面的 `chmod` 和 `mv`。

`tct` 本体支持 macOS 和 Linux，Release 只发布这两个平台的二进制。代码用 Unix 系统调用实现进程组、终端窗口尺寸和状态锁，`GOOS=windows` 编译失败。Windows 上先装 WSL，在 WSL 里安装并运行 `tct`，Windows 侧的 MCP 客户端通过 stdio 启动 WSL 里的 `tct mcp`。

## 从零上手

普通用户的完整路径是安装、`tct init`、`tct quickstart`、`tct quickstart --yes`、`eval "$(tct env)"`、`tct tui`、`tct down`。安装见上一节。

```bash
tct init
tct quickstart
tct quickstart --yes
eval "$(tct env)"
tct tui
tct down
```

下面的小节把每一步展开说明。

### 0. 先跑一遍向导

```bash
tct quickstart
```

这条命令列出配置凭据、环境检查、选型、创建、验证出口和清理资源的完整步骤，默认不访问腾讯云，也不创建实例。看完步骤后执行：

```bash
tct quickstart --yes
```

`--yes` 依次运行 `doctor`、`plan`、`up`、`check`，创建按秒计费的抢占式实例。没有凭据时先报 `CREDENTIALS_MISSING`，按提示运行 `tct init`。`quickstart` 的 TTL 默认 2 小时，可以在命令里改成 `--ttl 30m`。想分步执行、逐步确认每一步输出时，按下文操作。

### 1. 配置凭据

在腾讯云 CAM 创建密钥，授予 CVM 和 VPC 权限，然后运行：

```bash
tct init
```

`init` 交互式读取 SecretId 和 SecretKey，调用 `DescribeRegions` 验证凭据，写入 `~/.config/tct/credentials.json`，同时生成默认配置文件 `~/.config/tct/config.json`。两个文件的权限都是 `0600`。

非交互环境使用参数：

```bash
tct init --secret-id AKIDxxxxxxxxxxxxxxxx --secret-key xxxxxxxxxxxxxxxx --non-interactive
```

写到自定义位置：

```bash
tct init --credentials ~/.config/tct/work-credentials.json
```

后续命令读取这个文件时加 `--credentials ~/.config/tct/work-credentials.json`，或设置 `TCT_CRED=~/.config/tct/work-credentials.json`。

`--force` 覆盖已有凭据文件，并把配置文件重置为默认值。自动化环境可以跳过在线验证：

```bash
tct init --secret-id AKID... --secret-key ... --non-interactive --skip-verify
```

### 2. 查看价格

```bash
tct plan
```

输出按小时价排序的候选机型，包含地域、可用区、机型、CPU、内存、价格和库存。`plan` 不创建任何资源。

### 3. 创建并验证

```bash
tct up --ttl 2h
tct check
eval "$(tct env)"
tct tui
```

`up` 创建或复用实例，启动本地 SOCKS5，返回实例 ID、SOCKS URL 和到期时间。`check` 通过代理请求出口 IP，确认链路可用。`eval "$(tct env)"` 让当前终端走代理，`tct tui` 打开面板查看全部状态。

标准流程是 `quickstart -> plan -> up -> check -> exec/shell -> down`。`check` 放在创建之后、执行远程任务之前，出口不通时先修代理，再跑业务命令。

## 日常使用

```bash
# 打开交互面板
tct tui

# 当前 shell 注入代理环境变量
eval "$(tct env)"

# 打开远端 shell
tct shell

# 执行一次性命令
tct exec -- uname -a
tct exec -- systemctl --failed

# 查看状态
tct status

# 停止代理，保留实例
tct stop

# 重新启动代理
tct restart

# 停止代理并销毁全部资源
tct down
```

`pip` 处理 SOCKS 代理前需要安装 `PySocks`，缺依赖时报 `Missing dependencies for SOCKS support`。`npm` 和 `git` 直接使用 `socks5h://` 即可。

监听端口只实现 SOCKS5。把变量改成 `http://127.0.0.1:1080` 之后，客户端会发 HTTP `CONNECT`，代理直接断开，curl 返回退出码 56。保持 `socks5h://` 前缀即可。

`eval "$(tct env --shell sh)"` 会给当前 shell 注入全部变量，curl、git、npm 随后都走代理。验证出口：

```bash
eval "$(tct env --shell sh)"
curl https://api.ipify.org
unset ALL_PROXY all_proxy HTTP_PROXY http_proxy HTTPS_PROXY https_proxy NO_PROXY no_proxy
```

只用一个变量时写法相同：

```bash
export ALL_PROXY=socks5h://127.0.0.1:1080
curl https://api.ipify.org
```

只想让单次命令走代理时用 `curl --socks5-hostname 127.0.0.1:1080 URL`，或 `tct check` 验证链路。

fish 和 PowerShell 写法：

```bash
tct env --shell fish | source
```

```powershell
tct env --shell powershell | Out-String | Invoke-Expression
```

`tct env --shell powershell` 输出 `$env:NAME = 'socks5h://127.0.0.1:1080'` 形式的多行赋值，`Invoke-Expression` 逐行执行。PowerShell 管道会把每行拼成一个字符串，`Out-String` 保证换行保留。

## 人类模式与 AI 模式

同一个二进制面向两类使用者。默认设置照顾人，显式开关服务机器。

| 使用者 | 入口 | 输出 |
| --- | --- | --- |
| 人 | `tct tui`、`tct quickstart`、`tct status`、`tct list`、`tct plan`、`tct doctor` | 终端里是中文表格和状态面板 |
| AI | Agent Skill、`tct mcp`、`tct commands --json`、管理命令加 `--json` | 单个 JSON 文档或 MCP 工具结果 |

输出格式有四处来源，优先级从高到低：

1. `--text` 或 `--json`
2. `--output auto|text|json`
3. 配置文件里的 `output`
4. 内置默认值 `auto`

`auto` 在交互式终端输出中文表格和状态面板，在管道、重定向或文件里输出 JSON。配置文件里的 `output` 被设成 `json` 时，终端也显示 JSON，`tct` 会在 stderr 提示运行 `tct config set output auto` 恢复中文输出。

给 AI 使用时不必猜终端类型，显式加 `--json`，或者在客户端里启用 MCP 和 Skill。Agent 读取 `ok`、`data`、`error.code` 和 `error.hint`，按这些字段决定下一步。

### 人类入口

`tct tui` 启动交互面板，一屏显示这些内容：

| 区域 | 内容 |
| --- | --- |
| 环境 | 配置路径、状态目录、凭据状态 |
| 实例 | 实例 ID、地域、机型、公网 IP、云端状态 |
| 代理 | 代理进程状态、SOCKS URL、监听地址 |
| 计费 | 小时价、到期时间、Watchdog 状态 |
| 动作 | 创建、检查、打开 shell、查看日志、清理资源 |

面板需要交互式终端。通过管道或重定向运行 `tct tui` 返回 `INTERACTIVE_TERMINAL_REQUIRED`，提示改用 `tct status`。`tct tui --json` 返回面板状态快照，适合脚本采集。

不进入面板时，这些命令各自输出中文表格或状态面板：

```bash
tct status
tct list
tct plan
tct doctor
```

`tct status` 在默认 `auto` 模式下长这样：

```text
状态       正在使用
实例       ins-xxxxxxxx / TempCloudTunnel / S5.MEDIUM4 / 203.0.113.10
云端状态   运行中
代理状态   运行中
SOCKS URL  socks5h://127.0.0.1:1080
到期时间   2026-12-13T04:01:30Z
Watchdog   已启用，到期 2026-12-13T04:01:30Z

代理正在运行。下一步：
  eval "$(tct env)"    在当前终端启用代理
  tct check            验证代理出口
```

同样一条命令加 `--json` 返回结构化数据，字段与表格一致。脚本和 Agent 使用这个形式。

### AI 入口

三种接入方式可以同时使用：

```bash
# 安装 Agent Skill，让客户端按固定流程调用
tct skill install --client codex

# 启动 MCP 服务，让客户端直接调用工具
tct mcp --print-config codex

# 命令行显式要求 JSON
tct commands --json
tct status --json
```

Skill 提供流程、成本约束和错误恢复动作。MCP 提供 11 个工具，参数和返回值都是结构化数据。`--json` 适合脚本和一次性调用。

## 命令总览

运行 `tct commands` 输出机器可读的命令目录，包含每条命令的用法、参数、默认值、分类和示例。运行 `tct help COMMAND` 查看单条命令帮助。

### 入门

| 命令 | 用途 |
| --- | --- |
| `tct tui` | 打开交互面板，查看环境、实例、代理和到期时间，执行常用动作 |
| `tct quickstart` | 显示首次使用步骤，加 `--yes` 一次完成检查、创建和出口验证 |
| `tct init` | 配置腾讯云凭据和默认配置，验证后写入文件 |
| `tct help [命令 [子操作]]` | 显示全局、单条命令或 config/guide/skill 子操作帮助 |

### 实例

| 命令 | 用途 |
| --- | --- |
| `tct plan` | 查询低价抢占式机型，不创建资源 |
| `tct up` | 复用或创建实例，启动 SOCKS5 代理 |
| `tct list` | 列出本地和云端 `ManagedBy=tct` 实例 |
| `tct down` | 停止代理、终止实例、删除安全组 |
| `tct terminate` | 按实例 ID 终止指定实例，需要 `--yes` |
| `tct reap` | 清理超过 TTL 的实例，支持 `--dry-run` |

### 运行

| 命令 | 用途 |
| --- | --- |
| `tct status` | 合并本地状态、代理进程和云端实例状态 |
| `tct stop` | 停止本地 SOCKS5 代理，保留实例 |
| `tct restart` | 用状态文件重新启动本地 SOCKS5 代理 |
| `tct env` | 输出 sh、fish、PowerShell 代理环境变量脚本 |

### 远程

| 命令 | 用途 |
| --- | --- |
| `tct shell` | 打开带 PTY 的交互式 SSH shell |
| `tct exec -- COMMAND` | 执行一次性远程命令，保留远端退出码 |

### 诊断

| 命令 | 用途 |
| --- | --- |
| `tct check` | 通过代理请求出口 IP，验证链路 |
| `tct logs` | 读取或跟随代理日志 |
| `tct doctor` | 检查 Go 环境、操作系统、状态目录、凭据、在线认证、代理进程和监听端口，`--offline` 跳过在线认证 |
| `tct regions` | 列出账号可访问的地域 |

### 配置

| 命令 | 用途 |
| --- | --- |
| `tct config` | 读写用户配置：path、show、get、set、init |

### 集成

| 命令 | 用途 |
| --- | --- |
| `tct completion` | 生成 bash、zsh、fish、PowerShell、pwsh 补全脚本 |
| `tct commands` | 输出机器可读的命令目录 |
| `tct guide [主题]` | 查看内置教程：quickstart、credentials、agent、mcp、skill、troubleshooting |
| `tct skill` | 查看、定位和安装 Agent Skill |
| `tct mcp` | 启动 MCP stdio 服务，或打印客户端配置 |

## 创建参数

`plan` 和 `up` 共用选型参数：

| 参数 | 默认值 | 作用 |
| --- | --- | --- |
| `--region REGION` | 扫描全部地域 | 只查询一个地域 |
| `--zone ZONE` | 自动选择 | 指定可用区，需要 `--region` |
| `--instance-type TYPE` | 自动选择 | 指定 CVM 机型 |
| `--image-id ID` | 自动选择 Ubuntu | 指定镜像，需要 `--region` |
| `--max-hourly PRICE` | 不限 | 设置抢占式实例每小时最高价 |

`up` 额外支持：

| 参数 | 默认值 | 作用 |
| --- | --- | --- |
| `--ttl DURATION` | 不设置 | 实例存活时间，例如 `30m`、`2h`、`8h` |
| `--bandwidth MBPS` | `10` | 公网出带宽 |
| `--name NAME` | `TempCloudTunnel` | 实例标识，自动追加固定前缀 |
| `--ssh-source SOURCE` | `auto` | 安全组 SSH 来源 IPv4 或 CIDR |
| `--security-group-id ID` | 自动创建 | 复用安全组，需要 `--region` |
| `--listen-host HOST` | `127.0.0.1` | SOCKS5 监听地址 |
| `--listen-port PORT` | `1080` | SOCKS5 监听端口 |
| `--ssh-user USER` | `ubuntu` | SSH 用户名 |
| `--ssh-port PORT` | `22` | SSH 端口 |
| `--ssh-bind-address IP` | 系统路由 | SSH 连接使用的本机 IPv4 |
| `--accept-new-host-key` | 开启 | 首次连接时记录 SSH 主机键 |
| `--wait-timeout DURATION` | `12m` | 等待实例和代理就绪的时间 |
| `--dry-run` | 关闭 | 只选择候选机型，不创建资源 |
| `--no-proxy` | 关闭 | 创建实例但不启动本地代理 |

实例名称始终以 `TempCloudTunnel` 开头：

```bash
tct up --name dev
# 腾讯云实例名称：TempCloudTunnel-dev

tct up --name TempCloudTunnel-test
# 腾讯云实例名称：TempCloudTunnel-test
```

## 配置文件

配置文件默认位于 `~/.config/tct/config.json`，可以用 `--config PATH` 或 `TCT_CONFIG` 指定。文件不存在时使用内置默认值。

```bash
tct config path
tct config show
tct config get region
tct config set region ap-guangzhou
tct config set max_hourly 0.08
tct config init
```

可写键：

| 键 | 类型 | 默认值 | 作用 |
| --- | --- | --- | --- |
| `region` | string | 空 | 默认地域 |
| `max_hourly` | number | 0 | 默认每小时价格上限 |
| `name` | string | `TempCloudTunnel` | 默认实例标识 |
| `listen_host` | string | `127.0.0.1` | 默认 SOCKS5 监听地址 |
| `listen_port` | int | 1080 | 默认 SOCKS5 监听端口 |
| `ssh_user` | string | `ubuntu` | 默认 SSH 用户 |
| `ssh_port` | int | 22 | 默认 SSH 端口 |
| `ttl` | string | 空 | 默认 TTL，空值表示实例不自动过期 |
| `bandwidth_mbps` | int | 10 | 默认公网带宽 |
| `output` | string | `auto` | 输出格式：`auto`、`json` 或 `text`。`auto` 在终端显示中文表格和状态面板，在管道输出 JSON |
| `color` | string | `auto` | 文本输出颜色 |

命令行参数优先于配置文件。

全局选项 `--output auto|text|json` 可以放在命令前后，用来临时覆盖配置文件里的 `output`。`--text` 和 `--json` 的优先级更高。

```bash
tct --output text status
tct status --output json
```

`config show` 只输出配置文件里的参数，腾讯云密钥保存在 `credentials.json`，不会出现在这里。

## 凭据

CLI 按以下顺序读取凭据：

1. 环境变量 `TENCENTCLOUD_SECRET_ID` 和 `TENCENTCLOUD_SECRET_KEY`
2. `--credentials PATH` 指定的 JSON 文件
3. `TCT_CRED` 指定的 JSON 文件
4. `~/.config/tct/credentials.json`
5. 当前目录的 `.tct/credentials.json`，需要设置 `TCT_ALLOW_PROJECT_CREDENTIALS=1`

第 5 项默认关闭。项目目录里存在 `.tct/credentials.json` 但没有设置这个变量时，`tct` 只在错误详情里提示该路径，不读取文件内容。

JSON 文件格式：

```json
{
  "SecretId": "AKID...",
  "SecretKey": "..."
}
```

需要的 API 权限：

- CVM：`DescribeRegions`、`DescribeZoneInstanceConfigInfos`、`DescribeImages`、`RunInstances`、`DescribeInstances`、`TerminateInstances`
- VPC：`CreateSecurityGroupWithPolicies`、`DeleteSecurityGroup`

## TTL 与自动回收

`--ttl` 写入状态文件并启动本机 watchdog 进程。到期后 watchdog 执行 `tct reap`，停止代理、终止实例、删除安全组。

不传 `--ttl` 时实例不会自动过期，会持续计费到执行 `tct down` 或手动终止。短任务的习惯写法是 `tct up --ttl 30m`。

```bash
tct up --ttl 2h
tct status
# 到期时间  2026-12-13T10:00:00Z
# Watchdog  已启用，到期 2026-12-13T10:00:00Z

tct reap --dry-run
tct reap
```

watchdog 依赖本机进程存活。机器休眠或关机后 watchdog 不会触发，保留手动 `tct down` 的习惯。`tct reap` 只检查状态文件里记录的那一个实例，到期就执行 `down`。它不扫描云端其他实例，清理 orphan 要用 `tct list` 和 `tct terminate`。

```bash
tct reap
tct reap --dry-run
```

## AI 与脚本调用

管理类命令默认使用 `output=auto`：终端里输出中文表格和状态面板，接入管道或文件时输出单个 JSON 文档。`--text` 强制中文文本，`--json` 强制 JSON，`--output auto|text|json` 显式指定格式。优先级从高到低是 `--text`/`--json`、`--output`、配置文件 `output`、内置 `auto`。`env` 输出 shell 脚本，`completion` 输出补全脚本，`guide` 输出教程正文，这三条命令加 `--json` 后返回结构化结果。`help` 始终输出文本帮助，`skill show` 输出 SKILL.md 正文，`mcp` 输出 JSON-RPC，`shell` 和 `tui` 直接连接交互式终端。`logs --follow` 与 `--json` 同时使用时输出文本流。`tct tui --json` 返回面板状态快照，在非终端环境里也能采集。

配置文件里的 `output` 设为 `json` 时，终端也显示 JSON。运行 `tct config set output auto` 恢复终端中文输出。

成功响应：

```json
{
  "ok": true,
  "command": "up",
  "data": {},
  "generated_at": "2026-12-13T00:00:00Z"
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
    "details": {},
    "hint": "放宽 --max-hourly，换一个地域，或稍后重试。"
  },
  "generated_at": "2026-12-13T00:00:00Z"
}
```

调用方读取 `ok`、`error.code`、`error.hint` 和进程退出码：

- `0`：成功
- `1`：业务或运行环境错误
- `2`：命令或参数错误

推荐的 agent 工作流是 `tct quickstart --json`、`tct plan --json`、`tct up --json`、`tct check --json`、`tct exec --json`、`tct down --json`。所有资源都记录在状态目录中，JSON 输出包含实例 ID、地域、代理地址、到期时间和错误详情。流程仍是 `quickstart -> plan -> up -> check -> exec/shell -> down`。

完整的错误码表、状态机和 agent 提示词见 [docs/agent-integration.md](docs/agent-integration.md)。

### Agent 快速路径

先跑一次体检，确认凭据、状态目录和端口都可用：

```bash
tct doctor --json
tct doctor --json | jq '.data.ready'
```

`doctor` 输出 `ready` 布尔值，`checks` 数组逐项给出 `name`、`ok`、`value`，失败项带 `error`。`ready=false` 时先处理失败的检查项，再创建资源。

标准调用顺序：

```bash
tct quickstart --json
tct plan --max-hourly 0.08 --json
tct up --ttl 1h --listen-port 1080 --json
tct status --json
tct check --json
tct exec --json -- uname -a
tct down --json
```

每一步都返回单个 JSON 文档，读取 `data` 里的字段继续下一步。`up` 返回 `socks_url` 和 `expires_at`，`status` 返回 `active`、`cloud.state` 和 `proxy.state`，`check` 返回 `exit_ip`。任务结束后执行 `tct down`，这一步终止实例、删除安全组并清除本地状态。

常见错误码与处理动作：

| 错误码 | 含义 | 处理 |
| --- | --- | --- |
| `CREDENTIALS_MISSING` | 没有凭据 | 运行 `tct init` |
| `CREDENTIAL_VERIFY_FAILED` | 凭据在线验证失败 | 检查密钥和 CAM 权限 |
| `NO_SELLABLE_CANDIDATE` | 没有符合预算的机型 | 放宽 `--max-hourly` 或换地域 |
| `INSTANCE_QUERY_UNCONFIRMED` | 云端没有返回实例记录 | 保留本地状态，检查网络后重试 |
| `PROXY_START_FAILED` | 本地代理启动失败 | 换 `--listen-port`，再运行 `tct logs` |
| `CONFIRMATION_REQUIRED` | 缺少 `--yes` 或 `confirmed=true` | 补确认参数后重试 |

`tct help COMMAND` 接受 `--json` 和 `--text` 并输出同样的文本帮助，报错时 `--text` 输出人类可读错误。`tct logs --follow` 与 `--json` 同时使用时输出文本流，便于直接观察日志。

抢占式实例被回收后，`status` 返回 `cloud.reclaimed: true`，代理进程在 SSH 断开后自行退出。清理本地记录用 `tct down`，重建实例用 `tct up`。

凭据缺失或失效时，`status` 仍返回本地快照，`cloud.state` 为 `UNKNOWN`，并带 `credentials_error`。先运行 `tct doctor` 定位问题，再运行 `tct init` 修复凭据。

## MCP 接入

`tct mcp` 启动 MCP stdio 服务，提供 11 个工具、4 个资源、2 个提示词。

MCP 客户端先发送 `initialize`，再发送 `notifications/initialized`。未初始化时调用其他方法返回 `-32003`。

打印客户端配置：

```bash
tct mcp --print-config codex
tct mcp --print-config claude-code
tct mcp --print-config cursor
tct mcp --print-config vscode
```

`codex`、`claude`、`cursor`、`vscode` 输出可粘贴的配置片段。`claude-code` 输出 `claude mcp add` 安装命令。配置里的 `tct` 路径取当前可执行文件的绝对路径，传入的 `--config`、`--state-dir`、`--credentials` 也转成绝对路径，客户端的启动目录不影响结果。

Codex 配置示例：

```toml
[mcp_servers.tct]
command = "/usr/local/bin/tct"
args = ["mcp"]
```

Claude Code 一行安装：

```bash
claude mcp add tct -- /usr/local/bin/tct mcp
```

MCP 工具：

| 工具 | 作用 |
| --- | --- |
| `quickstart` | 返回首次使用步骤，`apply=true` 时执行完整流程 |
| `plan` | 查询低价机型 |
| `up` | 创建实例并启动 SOCKS5 |
| `status` | 查看实例和代理状态 |
| `exec` | 执行远程命令 |
| `check` | 验证代理出口 IP |
| `down` | 销毁实例和代理 |
| `logs` | 读取代理日志 |
| `doctor` | 诊断环境 |
| `regions` | 列出可访问地域 |
| `list` | 列出托管实例 |

MCP 资源提供 `tct://status`、`tct://commands`、`tct://state` 和 `tct://skill`。提示词提供 `open-cheap-proxy` 和 `diagnose-proxy`。

`up` 工具不传 `ttl` 时使用配置文件里的 `ttl`，默认配置没有过期时间。Agent 每次调用 `up` 时显式传 `ttl`。`quickstart` 工具默认只返回步骤，`apply=true` 才创建资源。

完整说明见 [docs/mcp.md](docs/mcp.md)。

## Agent Skill

Skill 把命令流程、JSON 契约、成本规则和错误恢复动作写进 Agent 的上下文。先安装 Skill：

```bash
tct skill install --client codex
```

安装到 Claude Code：

```bash
tct skill install --client claude
```

安装到当前项目的 `.agents/skills/tct/SKILL.md`：

```bash
tct skill install --project
```

`--client agents` 写到同一个项目位置。`--project` 覆盖 `--client`，`--project` 与 `--dest` 互斥。

查看内容和安装路径：

```bash
tct skill show
tct skill path --client codex
```

子命令帮助：

```bash
tct help skill install
```

升级 `tct` 后用 `--force` 刷新已有 Skill：

```bash
tct skill install --client codex --force
```

完整说明见 [docs/skill.md](docs/skill.md)。

## Shell 补全

```bash
# zsh
tct completion zsh > "${fpath[1]}/_tct"

# bash
tct completion bash > /usr/local/etc/bash_completion.d/tct

# fish
tct completion fish > ~/.config/fish/completions/tct.fish

# PowerShell
tct completion powershell | Out-String | Invoke-Expression
```

补全覆盖命令名、长选项、短选项、取值选项和枚举值。

Agent 需要结构化补全内容时使用 `tct completion zsh --json`，返回 `data.shell` 和 `data.script`。

## 实例生命周期

状态目录默认位于 `~/.local/state/tct`，权限为 `0700`。主要文件如下：

| 文件 | 用途 |
| --- | --- |
| `state.json` | 当前实例、地区、密码、TTL 和代理参数，权限 `0600` |
| `known_hosts` | 首次连接记录的 SSH 主机键 |
| `proxy-status.json` | 本地代理进程和监听状态 |
| `proxy.log` | 代理日志，达到 4 MiB 后轮转 |
| `watchdog.pid` | TTL watchdog 进程号 |
| `pending-run-*.json` | 创建请求尚未确认时的恢复记录 |
| `security-group-*.json` | 临时安全组记录 |

实例和代理的默认行为：

- `plan` 和 `up` 只考虑 `SELL` 状态的 `SPOTPAID` 机型，排除 GPU 和 FPGA。
- 排序依次比较每小时折扣价、库存、地域、可用区和机型。
- 镜像限定为官方 Ubuntu 公共镜像，优先 22.04、24.04、20.04，并匹配机型架构。
- 实例名始终以 `TempCloudTunnel` 开头，并用标签 `ManagedBy=tct`、`Purpose=socks5` 和 `TCTRunID` 关联资源。
- 创建响应丢失时，CLI 通过唯一的 `TCTRunID` 标签核对实例，避免重复创建。
- `up` 复用状态为 `RUNNING` 的实例。实例已终止或启动失败时，创建替代实例。
- `down` 先停止本地代理，再终止云端实例，最后清理安全组。某一步失败时保留状态记录，后续可以重试。
- `stop` 只停止本地代理，实例继续计费。`restart` 用状态文件恢复隧道。
- 抢占式实例按秒计费，公网流量另计，默认公网出口带宽为 10 Mbps。
- 抢占式实例可能被腾讯云回收。SSH 隧道断开后代理关闭，`status` 会显示具体状态。

## 文档

| 文档 | 内容 |
| --- | --- |
| [docs/tutorial.md](docs/tutorial.md) | 从零开始的完整教程 |
| [docs/cookbook.md](docs/cookbook.md) | 常见场景配方 |
| [docs/agent-integration.md](docs/agent-integration.md) | Agent 集成契约和错误码 |
| [docs/mcp.md](docs/mcp.md) | MCP 服务与客户端配置 |
| [docs/skill.md](docs/skill.md) | Agent Skill 安装与使用 |
| [docs/troubleshooting.md](docs/troubleshooting.md) | 故障排查 |
| [docs/security.md](docs/security.md) | 安全模型和权限 |
| [llms.txt](llms.txt) | 给大模型的精简项目说明 |

## 开发

```bash
git clone https://github.com/hangone/TempCloudTunnel.git
cd TempCloudTunnel
gofmt -w cmd internal
go test ./...
go test -race ./...
go vet ./...
go build -o tct ./cmd/tct
```

查看全部帮助：

```bash
./tct --help
./tct help up
./tct help exec
```

真实腾讯云流程需要在配置凭据的机器上验证：

```bash
tct init
tct plan
tct up --ttl 1h
tct status
tct check
tct exec -- uname -a
tct shell
tct down
```

## 项目结构

```text
cmd/tct/            CLI 入口
internal/app/       命令解析、注册表、状态、远程 shell、MCP 接线
internal/cloud/     腾讯云 CVM/VPC API 与机型筛选
internal/config/    配置文件读写与校验
internal/mcp/       MCP stdio 协议实现
internal/proxy/     SSH、SOCKS5 客户端与转发
internal/completion/ shell 补全生成器
docs/               教程与集成文档
skills/tct/          Agent Skill 源文件
```

## 参与贡献

提交改动前先阅读 [CONTRIBUTING.md](CONTRIBUTING.md)。安全问题请按 [SECURITY.md](SECURITY.md) 的方式报告。项目使用 [MIT License](LICENSE)。

## 致谢

TempCloudTunnel 借鉴了 [ProbiusOfficial/TCL](https://github.com/ProbiusOfficial/TCL) 的腾讯云抢占式实例方案。TCL 提供了地域扫描、低价实例选择和安全组创建的早期实现，本项目在此基础上重写为 Go 单二进制 CLI，并增加 SOCKS5、交互式 shell、远程命令执行、结构化输出、TTL 回收和 MCP 服务能力。
