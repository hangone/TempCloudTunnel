# TempCloudTunnel

[![CI](https://github.com/hangone/TempCloudTunnel/actions/workflows/ci.yml/badge.svg)](https://github.com/hangone/TempCloudTunnel/actions/workflows/ci.yml)
[![Release](https://img.shields.io/github/v/release/hangone/TempCloudTunnel)](https://github.com/hangone/TempCloudTunnel/releases)
[![License](https://img.shields.io/github/license/hangone/TempCloudTunnel)](LICENSE)

`tct` 是一个单二进制的腾讯云抢占式 CVM 工具。它自动挑选低价的 `SPOTPAID` 实例，创建实例和安全组，建立 SSH 隧道，在本机提供 SOCKS5 代理，并支持交互面板、交互式 shell、一次性远程命令、TTL 自动回收和结构化 JSON 输出。终端里默认显示中文表格和状态面板，接入脚本和 Agent 时输出 JSON。

在交互终端运行 `tct` 打开面板。首次使用按 `i` 配置腾讯云凭据，按 `p` 比较价格，再按 `n` 选择使用时长。按 `?` 查看帮助。脚本和 Agent 可以使用 `--json`、Agent Skill 或 MCP 服务。

实例默认命名为 `TempCloudTunnel`，所有托管资源带 `ManagedBy=tct` 标签。适合临时出口、远程排障、爬虫出口和由脚本或 AI agent 管理的短生命周期云主机。

## 功能

- 扫描腾讯云地域，筛选可售的抢占式 CVM，按小时价、库存和地域排序。
- 创建 Ubuntu 实例、临时安全组和 SSH 隧道，在本机启动 `socks5h://127.0.0.1:1080`。
- 提供 26 个命令，覆盖交互面板、首次向导、初始化、选型、创建、状态、远程执行、诊断、配置、补全、Skill 和 MCP。
- `tct tui` 在首页显示实例、代理、到期时间和当前可用操作。按 `?` 查看环境、凭据来源和全部快捷键。
- `tct shell` 进入带 PTY 的交互式远端 shell，同步终端窗口尺寸。
- `tct exec` 执行一次性远端命令，保留远端退出码，支持实时输出和超时。
- `--ttl` 设置实例存活时间，本机 watchdog 到期自动执行回收。
- `tct quickstart` 显示首次使用步骤，`tct quickstart --yes` 一次完成检查、创建和出口验证。
- 管理命令在终端输出中文表格和状态面板，在管道或文件输出 JSON。错误包含修复提示和稳定错误码。
- 内置 MCP stdio 服务，提供 15 个工具、4 个资源和 2 个提示词，可直接接入 Codex、Claude Code、Cursor、VS Code。
- 内置 Agent Skill，`tct skill install --client codex` 一条命令完成安装。
- 记录实例状态、临时安全组和不确定的创建请求，后续命令可以核对并清理。
- 生成 bash、zsh、fish、PowerShell 补全脚本。
- 使用 Go 编译成单个二进制，支持 macOS、Linux 和 Windows。

## 安装

需要 Go 1.26 或更高版本：

```bash
git clone https://github.com/hangone/TempCloudTunnel.git
cd TempCloudTunnel
go mod download
go build -o tct ./cmd/tct
./tct --version
```

`tct --version`、`tct version` 和 `tct -version` 输出相同的版本行。

Windows 上执行 `go build -o tct.exe ./cmd/tct`，然后运行 `.\tct.exe --version`。

也可以安装到 Go 的用户二进制目录：

```bash
go install github.com/hangone/TempCloudTunnel/cmd/tct@latest
```

预编译版本发布在 [GitHub Releases](https://github.com/hangone/TempCloudTunnel/releases)。Release 提供六个平台二进制，并附带 `SHA256SUMS.txt`、`LICENSE` 和 `THIRD_PARTY_NOTICES.md`：

| 平台 | 文件名 |
| --- | --- |
| macOS Apple Silicon | `tct_darwin_arm64` |
| macOS Intel | `tct_darwin_amd64` |
| Linux x86_64 | `tct_linux_amd64` |
| Linux ARM64 | `tct_linux_arm64` |
| Windows x86_64 | `tct_windows_amd64.exe` |
| Windows ARM64 | `tct_windows_arm64.exe` |

下载对应平台的二进制和 `SHA256SUMS.txt`，先校验文件：

```bash
shasum -a 256 -c SHA256SUMS.txt --ignore-missing
```

Linux 上用 `sha256sum -c SHA256SUMS.txt --ignore-missing`。Windows 上用 PowerShell 对照 `SHA256SUMS.txt` 校验：

```powershell
$entries = Get-Content .\SHA256SUMS.txt | ForEach-Object { $hash, $name = $_ -split '\s+', 2; [pscustomobject]@{ Hash = $hash.ToLower(); Name = $name } }
$entry = $entries | Where-Object Name -eq 'tct_windows_amd64.exe'
if ((Get-FileHash .\tct_windows_amd64.exe -Algorithm SHA256).Hash.ToLower() -ne $entry.Hash) { throw 'SHA256 校验失败' }
```

校验通过后安装。macOS：

```bash
chmod +x tct_darwin_arm64
xattr -d com.apple.quarantine tct_darwin_arm64
sudo mv tct_darwin_arm64 /usr/local/bin/tct
tct --help
```

Linux：

```bash
chmod +x tct_linux_amd64
sudo mv tct_linux_amd64 /usr/local/bin/tct
tct --help
```

Windows 上直接运行下载的 `.exe` 文件，也可以改名为 `tct.exe` 后放入 `PATH` 目录。PowerShell、cmd 和 Windows Terminal 均可运行。

macOS 首次运行被 Gatekeeper 拦截时执行 `xattr -d com.apple.quarantine /usr/local/bin/tct`。

`tct` 支持 macOS、Linux 和 Windows，Release 覆盖三个系统的 amd64 和 arm64 架构。Windows 构建使用原生进程管理、终端交互和 MCP stdio 实现。

## 从零上手

安装后运行 `tct`，在源码目录编译后运行 `./tct`。首次使用按 `i` 配置凭据。按 `p` 查价，在报价页按 `n` 进入创建预览。用左右键选时长，核对预估费用和回收时间，再按 `n` 创建。实际费用按创建时的报价计算，公网流量另计。

代理就绪后按 `q`，终端会保留地址、启用命令、到期时间和清理命令。复制启用命令到当前终端。结束时重新运行 `tct`，按 `d` 核对实例，再按 `d` 销毁。

也可以逐条运行命令。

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

`init` 交互式读取 SecretId 和 SecretKey，调用 `DescribeRegions` 验证凭据。未设置 `XDG_CONFIG_HOME` 时写入 `~/.config/tct/credentials.json` 和 `~/.config/tct/config.json`；设置 `XDG_CONFIG_HOME` 时写入 `$XDG_CONFIG_HOME/tct/credentials.json` 和 `$XDG_CONFIG_HOME/tct/config.json`。macOS 和 Linux 上两个文件的权限都是 `0600`，Windows 上文件继承目录 ACL。配置文件缺失时创建默认配置并返回 `config_created=true`；配置文件已存在且未传 `--force` 时保留原文件并返回 `config_created=false`；凭据文件已存在且未传 `--force` 时返回 `CREDENTIAL_FILE_EXISTS`。使用临时凭据时追加 `Token`，`init` 通过 `--token` 接收，JSON 文件通过 `Token` 字段保存。

非交互环境使用参数：

```bash
tct init --secret-id AKIDxxxxxxxxxxxxxxxx --secret-key xxxxxxxxxxxxxxxx --non-interactive
```

临时凭据写法：

```bash
tct init --secret-id AKID... --secret-key ... --token ... --non-interactive
```

写到自定义位置：

```bash
tct init --credentials ~/.config/tct/work-credentials.json
```

后续命令读取这个文件时加 `--credentials ~/.config/tct/work-credentials.json`，或设置 `TCT_CRED=~/.config/tct/work-credentials.json`。

`--force` 覆盖已有凭据文件，并把配置文件重置为默认值，此时返回 `config_created=true`。自动化环境可以跳过在线验证：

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

`tct check` 收到 HTTP 2xx 和完整的纯文本 IPv4 或 IPv6 地址时返回成功。请求超时、HTTP 错误或响应格式错误时，命令以退出码 `1` 返回 `PROXY_CHECK_FAILED`。`quickstart --yes` 遇到出口检查失败时保留已创建的实例，将 `check` 步骤标为 `failed`。此时实例仍在计费，运行 `tct check` 重试，或运行 `tct down` 回收。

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

代理只支持 TCP CONNECT，并发连接上限默认 128，连接空闲 10 分钟后关闭，关闭时保留双向半关闭语义。Linux 上代理通过 `SO_PEERCRED` 校验本地 TCP 对端 UID，只接受与当前进程同一用户的连接。macOS 和 Windows 内核对 TCP 套接字不提供对端凭证，代理跳过 UID 校验，依靠仅监听回环地址限制访问范围。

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

`tct env` 输出的脚本会清理继承来的 `SOCKS5_PROXY`：sh、bash、zsh 使用 `unset SOCKS5_PROXY`，fish 使用 `set -e SOCKS5_PROXY`，PowerShell 和 pwsh 使用 `Remove-Item Env:SOCKS5_PROXY -ErrorAction SilentlyContinue`。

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

`auto` 在交互式终端输出中文表格和状态面板，在管道、重定向或文件里输出 JSON。配置文件里的 `output` 被设成 `json` 时，终端也显示 JSON，`tct` 会在 stderr 提示运行 `tct config set output auto` 恢复中文输出。`tct tui` 例外：配置文件里的 `output=json` 仍打开交互面板；显式 `--json` 或 `--output json` 返回一次面板快照，显式 `--text` 仍进入面板。

`tct exec --stream` 实时转发远端的标准输出和标准错误，保留远端退出码。`--stream` 优先于 `--json`。需要结构化结果时使用 `tct exec --json -- COMMAND`。

给 AI 使用时不必猜终端类型，显式加 `--json`，或者在客户端里启用 MCP 和 Skill。Agent 读取 `ok`、`data`、`error.code` 和 `error.hint`，按这些字段决定下一步。

### 人类入口

在交互式终端（标准输入和标准输出都连接到终端，且 `TERM` 不是 `dumb`）不带参数运行 `tct` 打开交互面板；在终端加 `--text` 或在 `TERM=dumb` 环境运行显示欢迎页，标准输出接到管道或文件且没有命令时返回 `ARGUMENT_INVALID`。`tct tui` 打开交互面板。首页按当前状态显示可用操作，用 `↑`、`↓` 选择，按 `Enter` 执行。按 `?` 或 `h` 查看配置路径、凭据来源、完整状态和快捷键。`tct --help` 按任务列出命令，`tct help up` 显示单条命令的示例和参数。

| 按键 | 操作 |
| --- | --- |
| `i` | 首次配置腾讯云凭据，输入时隐藏字符 |
| `p` | 查询机型和小时价，按 `r` 更新报价，按 `n` 预览创建费用 |
| `v` | 诊断凭据、目录和端口，优先显示需要处理的项目 |
| `n` | 查看计费方式，用 `←`、`→` 选时长，再按 `n` 创建 |
| `r`、`c` | 刷新状态、检查出口 IP 和耗时 |
| `x`、`u` | 暂停或恢复本地代理。暂停期间实例继续计费 |
| `s` | 连接当前实例的 shell，输入 `exit` 返回面板 |
| `l` | 查看最近 100 行代理日志，用 `↑`、`↓` 滚动，用 `←`、`→` 翻页，按 `r` 刷新 |
| `d` | 核对实例 ID 和地域，再按 `d` 销毁 |
| `Esc`、`q` | 取消确认、返回首页，或从首页退出面板 |

面板随窗口尺寸调整。确认信息超过窗口时，放大窗口后再确认。`NO_COLOR=1 tct` 临时使用纯文本标记，`tct config set color never` 保存偏好，`tct config set color auto` 恢复自动配色。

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
状态：正在使用，代理运行中
SOCKS URL  socks5h://127.0.0.1:1080
到期时间   2026-12-13T04:01:30Z
Watchdog   已启用，PID 4321

下一步：
  eval "$(tct env)"  在当前终端启用代理
  tct check          验证代理出口
  tct down           清理实例并停止计费

实例 ID   ins-xxxxxxxx
地域      ap-guangzhou
公网 IP   203.0.113.10
机型      S5.MEDIUM4
名称      TempCloudTunnel
```

同样一条命令加 `--json` 返回完整结构化字段，表格展示其中的信息摘要。脚本和 Agent 使用这个形式。

### AI 入口

三种接入方式可以同时使用：

```bash
# 安装 Agent Skill，让客户端按固定流程调用
tct skill install --client codex

# 打印 codex 客户端配置；tct mcp 启动 stdio MCP 服务
tct mcp --print-config codex

# 命令行显式要求 JSON
tct commands --json
tct status --json
```

Skill 提供流程、成本约束和错误恢复动作。MCP 提供 15 个工具，参数和返回值都是结构化数据。`--json` 适合脚本和一次性调用。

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
| `tct terminate` | 按实例 ID 终止带 `ManagedBy=tct` 标签的指定实例，需要 `--yes` |
| `tct reap` | 清理超过 TTL 的实例，支持 `--dry-run` |

### 运行

| 命令 | 用途 |
| --- | --- |
| `tct status` | 合并本地状态、代理进程和云端实例状态 |
| `tct stop` | 停止本地 SOCKS5 代理，保留实例 |
| `tct restart` | 用状态文件重新启动本地 SOCKS5 代理 |
| `tct env` | 输出 sh、bash、zsh、fish、powershell、pwsh 代理环境变量脚本 |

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
| `tct doctor` | 检查 Go 环境、操作系统、配置目录、配置文件、状态目录、凭据、在线认证、代理进程和监听端口，`--offline` 跳过在线认证 |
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
| `--ssh-source SOURCE` | `0.0.0.0/0` | 安全组 SSH 来源，默认对所有 IPv4 开放，可填 `auto` 或 IPv4/CIDR |
| `--security-group-id ID` | 自动创建 | 复用安全组，需要 `--region` |
| `--listen-host HOST` | `127.0.0.1` | SOCKS5 监听地址 |
| `--listen-port PORT` | `1080` | SOCKS5 监听端口 |
| `--ssh-user USER` | `ubuntu` | SSH 用户名 |
| `--ssh-port PORT` | `22` | SSH 端口 |
| `--ssh-bind-address IP` | macOS 自动探测 `en0`/`en1` 网卡 IPv4，其他系统使用系统路由 | SSH 连接使用的本机 IPv4，显式值优先，切换 Wi-Fi 后重启代理 |
| `--accept-new-host-key` | 开启 | 首次连接时记录 SSH 主机键 |
| `--wait-timeout DURATION` | `12m` | 等待实例公网 IP、SSH 就绪和代理启动的总时长，SSH 就绪前每 3 秒重试 |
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

配置文件默认位于 `$XDG_CONFIG_HOME/tct/config.json`；未设置 `XDG_CONFIG_HOME` 时位于 `~/.config/tct/config.json`。可以用 `--config PATH` 或 `TCT_CONFIG` 指定，优先级依次为 `--config`、`TCT_CONFIG`、`XDG_CONFIG_HOME`、`~/.config`。文件不存在时使用内置默认值。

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
| `region` | string | 空 | 默认地域，格式 `^[a-z0-9]+(?:-[a-z0-9]+)*$`，例如 `ap-guangzhou` |
| `max_hourly` | number | 0 | 默认每小时价格上限 |
| `name` | string | `TempCloudTunnel` | 默认实例标识，加 `TempCloudTunnel-` 前缀后最长 128 字节 |
| `listen_host` | string | `127.0.0.1` | 默认 SOCKS5 监听地址 |
| `listen_port` | int | 1080 | 默认 SOCKS5 监听端口 |
| `ssh_user` | string | `ubuntu` | 默认 SSH 用户 |
| `ssh_port` | int | 22 | 默认 SSH 端口 |
| `ttl` | string | 空 | 默认 TTL，空值表示实例不自动过期 |
| `bandwidth_mbps` | int | 10 | 默认公网带宽，取 1 到 200 |
| `output` | string | `auto` | 输出格式：`auto`、`json` 或 `text`。`auto` 在终端显示中文表格和状态面板，在管道输出 JSON |
| `color` | string | `auto` | 文本输出颜色 |

命令行参数优先于配置文件。

全局选项 `--output auto|text|json` 可以放在命令前后，用来临时覆盖配置文件里的 `output`。`--text` 和 `--json` 的优先级更高。

```bash
tct --output text status
tct status --output json
```

`completion` 自己解析参数，只接受 `--text`、`--json`、`--help` 和 `-h`，传入其他参数（包括 `--config`、`--state-dir`、`--credentials`、`--output`）返回 `ARGUMENT_INVALID`。`tct mcp` 自己解析参数，接受 `--config`、`--state-dir`、`--credentials`、`--print-config`、`--text`、`--json` 和帮助选项，`--output` 返回 `ARGUMENT_INVALID`。

`config show` 输出 `config.Load` 合并内置默认值后的生效配置：未写入配置文件的字段显示默认值，已写入的字段显示文件值。腾讯云密钥保存在 `credentials.json`，不会出现在这里。

配置文件必须是普通文件。路径指向符号链接、目录或特殊文件时，读取配置返回 `CONFIG_FILE_NOT_REGULAR`。

macOS 和 Linux 上，配置目录权限必须是 `0700`，配置文件权限必须是 `0600`。已有目录权限宽于 `0700` 时，读取和保存配置返回 `CONFIG_DIRECTORY_PERMISSIONS`；配置文件权限宽于 `0600` 时返回 `CONFIG_FILE_PERMISSIONS`。Windows 上跳过 POSIX 权限位检查，文件继承目录 ACL。

## 凭据

CLI 按以下顺序读取凭据：

1. 环境变量 `TENCENTCLOUD_SECRET_ID`、`TENCENTCLOUD_SECRET_KEY` 和可选的 `TENCENTCLOUD_SESSION_TOKEN`（也接受 `TENCENTCLOUD_TOKEN`）
2. `--credentials PATH` 指定的 JSON 文件
3. `TCT_CRED` 指定的 JSON 文件
4. `$XDG_CONFIG_HOME/tct/credentials.json`（未设置 `XDG_CONFIG_HOME` 时为 `~/.config/tct/credentials.json`）
5. 当前目录的 `.tct/credentials.json`，需要设置 `TCT_ALLOW_PROJECT_CREDENTIALS=1`（也接受 `true`、`yes`、`on`）

传入 `--credentials PATH` 或设置 `TCT_CRED` 后，搜索范围限定在该文件；文件缺失时直接返回 `CREDENTIALS_MISSING`。环境变量要求 `TENCENTCLOUD_SECRET_ID` 和 `TENCENTCLOUD_SECRET_KEY` 同时非空；缺少任意一项时继续搜索凭据文件。第 5 项默认关闭，项目目录里存在 `.tct/credentials.json` 且未设置这个变量时，`tct` 只在错误详情的 `project_file` 字段里给出该路径。

JSON 文件格式：

```json
{
  "SecretId": "AKID...",
  "SecretKey": "...",
  "Token": "..."
}
```

`Token` 是可选字段，保存临时凭据的会话令牌。不使用时省略。

macOS 和 Linux 上，凭据文件权限必须是 `0600`，所在目录权限必须是 `0700`。加载凭据时文件权限过宽返回 `CREDENTIAL_FILE_PERMISSIONS`，目录权限过宽返回 `CREDENTIAL_DIR_PERMISSIONS`；`tct init` 写入凭据时已有目录权限过宽返回 `CREDENTIAL_DIR_PERMISSIONS_FAILED`。Windows 上跳过 POSIX 权限位检查，文件继承目录 ACL。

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
# Watchdog  已启用，PID 12345

tct reap --dry-run
tct reap
```

`tct up` 直接输出时显示 `Watchdog  已启用`。`tct status` 在到期时间与实例相同时省略重复的到期时间，并显示 watchdog 进程号。

watchdog 依赖本机进程存活。机器休眠或关机后 watchdog 不会触发，保留手动 `tct down` 的习惯。`tct reap` 只检查状态文件里记录的那一个实例，到期就执行 `down`。它不扫描云端其他实例，清理 orphan 要用 `tct list` 和 `tct terminate`。

```bash
tct reap
tct reap --dry-run
```

## AI 与脚本调用

管理类命令默认使用 `output=auto`：终端里输出中文表格和状态面板，接入管道或文件时输出单个 JSON 文档。`--text` 强制中文文本，`--json` 强制 JSON，`--output auto|text|json` 显式指定格式。优先级从高到低是 `--text`/`--json`、`--output`、配置文件 `output`、内置 `auto`。固定输出规则如下：`env` 默认输出 shell 脚本，显式 `--json` 返回 `data.shell`、`data.socks_url`、`data.variables` 和 `data.script`，`--output` 保持脚本输出；`completion` 自己解析参数，只接受 `--text`、`--json`、`--help` 和 `-h`，默认输出补全脚本，`--json` 返回 `data.shell` 和 `data.script`；`guide` 默认输出教程正文，显式 `--json` 返回 `data.topic` 和 `data.content`，`--output` 保持文本；`skill show` 默认输出 SKILL.md 正文，显式 `--json` 返回 `data.action`、`data.name` 和 `data.content`，`--output` 保持文本；`skill path` 和 `skill install` 支持常规 JSON 输出。`help` 始终输出文本帮助，`mcp` 输出 JSON-RPC，`shell` 和 `tui` 直接连接交互式终端。`logs --follow` 与 `--json` 同时使用时输出文本流。`tct tui --json` 返回面板状态快照，在非终端环境里也能采集。

配置文件里的 `output` 设为 `json` 时，终端也显示 JSON。运行 `tct config set output auto` 恢复终端中文输出。`tct tui` 例外：配置文件里的 `output=json` 仍打开交互面板；显式 `--json` 或 `--output json` 返回一次面板快照，显式 `--text` 仍进入面板。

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
    "details": {
      "query_errors": []
    },
    "hint": "放宽 --max-hourly，或去掉 --region 和 --instance-type 后重试 tct plan。"
  },
  "generated_at": "2026-12-13T00:00:00Z"
}
```

调用方读取 `ok`、`error.code`、`error.hint` 和进程退出码：

- `0`：成功
- `1`：业务或运行环境错误
- `2`：命令或参数错误

推荐的 agent 工作流是 `tct quickstart --json`、`tct plan --json`、`tct up --json`、`tct check --json`、`tct exec --json`、`tct down --json`。所有资源都记录在状态目录中，JSON 输出包含实例 ID、地域、代理地址、到期时间和错误详情。流程仍是 `quickstart -> plan -> up -> check -> exec/shell -> down`。

常用错误码表、状态机和 agent 提示词见 [docs/agent-integration.md](docs/agent-integration.md)。

### Agent 快速路径

先跑一次体检，确认凭据、状态目录和端口都可用：

```bash
tct doctor --json
tct doctor --json | jq '.data.ready'
```

`doctor` 输出 `ready` 布尔值，`checks` 数组逐项给出 `name`、`ok`、`value`；失败项带 `error`，提醒项带 `warning`。检查项顺序为 `go`、`platform`、`config_dir`、`config_file`、`state_dir`、`credentials`、`cloud_client`、`credentials_online`、`proxy_status`、`default_port`，凭据可用且未传 `--offline` 时才包含 `credentials_online`，配置文件不存在时 `config_file` 为提醒项。`credentials_online` 遇到非凭据类在线错误（例如网络超时）时同时保留 `error` 和 `warning`，并保持 `ok=true`；`proxy_status` 为 `stopped` 或 `starting` 时写入 `warning`。提醒项不改变 `ok` 和 `ready`，只有 `ok=false` 的失败项令 `ready=false`；文本输出把提醒项显示为「提醒」行，并在没有失败项时显示「检查结果：可以使用，有 N 项提醒。」。`ready=false` 时先处理失败的检查项，再创建资源。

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
| `PROXY_START_FAILED` | 本地代理启动失败或 SSH 等待超时 | 保留实例；看 `tct logs`，修复后运行 `tct restart`，或 `tct down` 清理 |
| `PROXY_NOT_RUNNING` | 需要代理的操作发现本地代理未运行 | 运行 `tct up` 或 `tct restart` |
| `INSTANCE_PROTECTED` | 实例开启了销毁保护 | 在腾讯云控制台关闭销毁保护后重试 |
| `INSTANCE_RESTRICTED` | 实例处于受限状态 | 查看腾讯云控制台的限制说明，恢复后重试 |
| `INSTANCE_OPERATION_FAILED` | 实例最近一次操作失败 | 查看腾讯云控制台的操作记录后重试 |
| `INSTANCE_NOT_MANAGED` | 目标实例没有 `ManagedBy=tct` 标签 | 先运行 `tct list` 核对实例 ID |
| `QUICKSTART_FAILED` | `quickstart --yes` 的某个步骤失败 | 按 `error.details.steps` 处理失败步骤，已创建的实例保留 |
| `CONFIRMATION_REQUIRED` | 缺少 `--yes` 或 `confirmed=true` | 补确认参数后重试 |

`tct help COMMAND` 接受 `--json` 和 `--text` 并输出同样的文本帮助，报错时 `--text` 输出人类可读错误。`tct logs --follow` 与 `--json` 同时使用时输出文本流，便于直接观察日志。

抢占式实例被回收后，`status` 返回 `cloud.reclaimed: true`，代理进程在 SSH 断开后自行退出。清理本地记录用 `tct down`，重建实例用 `tct up`。`status` 查到实例时 `cloud.present` 为 `!cloud.reclaimed`，实例状态为 `TERMINATED` 或 `LAUNCH_FAILED` 时 `cloud.present` 为 `false`、`cloud.reclaimed` 为 `true`。

凭据缺失或失效时，本地有实例记录的 `status` 返回本地快照，`cloud.state` 为 `UNKNOWN`，并带 `credentials_error`。本地没有实例记录时，`status` 返回空快照，不带 `credentials_error`，`cloud.state` 和 `cloud.present` 为 `null`，`cloud.reclaimed` 为 `false`。`list` 和 `doctor` 在凭据加载失败时仍返回成功结果，并带 `credentials_error`。先运行 `tct doctor` 定位问题，再运行 `tct init` 修复凭据。

`status` 的 `cloud` 对象和 `list` 的实例条目带云端明细字段：`zone`、`instance_type`、`instance_charge_type`、`restrict_state`、`disable_api_termination`、`latest_operation`、`latest_operation_state`、`security_group_ids`、`ipv6_addresses`、`run_id`、`managed_by` 和 `tags`。字段为空的条目会被省略。

`exec` 超时返回 `REMOTE_COMMAND_TIMEOUT`，失败响应和文本输出保留 `timed_out: true`、`stdout`、`stderr`、`duration_seconds`、`exit_code`、`instance_id`、`ssh_host`、`ssh_user` 和 `command` 字段，能看到超时前已经产生的输出；加 `--stream` 时输出已实时写入终端，详情中的 `stdout` 和 `stderr` 为空。

`tct commands --json` 的 `flags` 每项包含 `name`、`value`、`default`、`description`，带短选项时增加 `short` 字段；`subcommands` 的条目带自身 `flags`；`global_flags` 的每项都带 `description`。

## MCP 接入

`tct mcp` 启动 MCP stdio 服务，提供 15 个工具、4 个资源、2 个提示词。

MCP 客户端先发送 `initialize`，再发送 `notifications/initialized`。未初始化时调用除 `initialize` 和 `ping` 外的方法返回 `-32003`。

打印客户端配置：

```bash
tct mcp --print-config codex
tct mcp --print-config claude-code
tct mcp --print-config cursor
tct mcp --print-config vscode
```

`codex`、`claude`、`cursor`、`vscode` 输出可粘贴的配置片段。`claude-desktop` 和 `claude_desktop` 输出 `claude` 配置，`vs-code` 输出 `vscode` 配置，`claude-code` 输出 `claude mcp add` 安装命令。`--print-config` 同时接受 `--print-config=CLIENT` 写法。配置里的 `tct` 路径取当前可执行文件的绝对路径，传入的 `--config`、`--state-dir`、`--credentials` 也转成绝对路径，客户端的启动目录不影响结果。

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
| `logs` | 读取代理日志 |
| `doctor` | 诊断环境 |
| `regions` | 列出可访问地域 |
| `list` | 列出托管实例 |
| `stop` | 停止本地代理，保留实例 |
| `restart` | 用状态文件重启本地代理 |
| `terminate` | 按地域和实例 ID 终止托管实例，需要 `confirmed=true` |
| `reap` | 清理超过 TTL 的实例，`dry_run=true` 时只报告 |
| `down` | 销毁实例和代理，需要 `confirmed=true` |

MCP 资源提供 `tct://status`、`tct://commands`、`tct://state` 和 `tct://skill`。提示词提供 `open-cheap-proxy` 和 `diagnose-proxy`。

`up` 工具不传 `ttl` 时使用配置文件里的 `ttl`，默认配置没有过期时间。Agent 每次调用 `up` 时显式传 `ttl`。`up` 还支持 `ssh_source`、`security_group_id`、`ssh_user`、`ssh_port`、`ssh_bind_address`、`accept_new_host_key` 和 `dry_run`；`restart` 支持 `listen_host`、`listen_port` 和 `ssh_bind_address`；`stop` 无参数；`reap` 支持 `dry_run`；`terminate` 必填 `region`、`instance_id` 和 `confirmed`。`quickstart` 工具默认只返回步骤，`apply=true` 才创建资源。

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

状态目录默认位于 `~/.local/state/tct`；设置 `XDG_STATE_HOME` 时位于 `$XDG_STATE_HOME/tct`，也可用 `--state-dir` 或 `TCT_STATE_DIR` 指定。macOS 和 Linux 上，目录权限必须是 `0700`，状态文件权限必须是 `0600`。新建目录权限为 `0700`；已有目录权限过宽时，写状态的命令直接返回 `STATE_DIR_PERMISSIONS_FAILED`，`tct doctor` 同时报告失败并提示运行 `chmod 700`。Windows 上跳过 POSIX 权限位检查，文件继承目录 ACL。主要文件如下：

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

- `plan` 和 `up` 调用 `DescribeZoneInstanceConfigInfos` 时把 `zone`、`instance-type` 和 `instance-charge-type=SPOTPAID` 写入请求 `Filters`；候选要求 `InstanceChargeType` 为 `SPOTPAID`、`Status` 为 `SELL` 且 `StatusCategory` 不为 `WithoutStock`，并排除 GPU/FPGA 机型（`Gpu`、`GpuCount` 或 `Fpga` 大于 0）。
- 排序依次比较每小时折扣价、库存、地域、可用区和机型。
- 镜像限定为官方 Ubuntu 公共镜像，优先 22.04、24.04、20.04，并匹配机型架构。
- 实例名始终以 `TempCloudTunnel` 开头，实例和临时安全组都用标签 `ManagedBy=tct`、`Purpose=socks5` 和 `TCTRunID` 关联资源。
- 临时安全组入站只开放 SSH 端口，出站规则为 `Protocol=ALL`、`Port="all"`。
- 创建响应丢失时，CLI 通过唯一的 `TCTRunID` 标签核对实例，避免重复创建。
- `up` 复用状态为 `RUNNING` 的实例。实例已终止或启动失败时，创建替代实例。
- `down` 先停止本地代理，再终止云端实例，最后清理安全组。某一步失败时保留状态记录，后续可以重试。
- `terminate` 始终要求目标实例带 `ManagedBy=tct` 标签，本地状态匹配也要求这个标签。腾讯云返回实例创建中时，终止请求每 2 秒重试直到成功或超时（`terminate` 命令总时限 3 分钟，`down` 清理阶段 2 分钟）；销毁保护返回 `INSTANCE_PROTECTED`；云端状态为 `TERMINATED`、`TERMINATING` 或查询不到时按已终止处理。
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

提交改动前先阅读 [CONTRIBUTING.md](CONTRIBUTING.md)。安全问题请按 [SECURITY.md](SECURITY.md) 的方式报告。项目使用 [MIT License](LICENSE)，第三方许可见 [THIRD_PARTY_NOTICES.md](THIRD_PARTY_NOTICES.md)。

## 致谢

TempCloudTunnel 借鉴了 [ProbiusOfficial/TCL](https://github.com/ProbiusOfficial/TCL) 的腾讯云抢占式实例方案。TCL 提供了地域扫描、低价实例选择和安全组创建的早期实现，本项目在此基础上重写为 Go 单二进制 CLI，并增加 SOCKS5、交互式 shell、远程命令执行、结构化输出、TTL 回收和 MCP 服务能力。
