# TempCloudTunnel 从零上手教程

`tct` 用腾讯云的抢占式实例给你一台临时机器，并把这台机器变成你本机的 SOCKS5 代理。一条命令创建，一条命令清理，按秒计费。

适用读者：第一次用 `tct` 的人。手里有腾讯云账号，需要一台临时公网出口机器。

读完这一篇，你能完成这些事：装好 `tct`，配好最小权限子账号，创建一台按秒计费的抢占式 CVM，拿到 `socks5h://127.0.0.1:1080` 代理，验证出口 IP，进入远端 shell，执行远程命令，最后销毁实例。

## 先看输出规则

在终端直接运行命令，`tct` 输出中文表格和状态面板。把输出接到管道或文件时，`tct` 输出 JSON。两种模式包含同样的信息。

```bash
tct status          # 终端里看中文表格
tct status | jq     # 管道里得到 JSON
tct status --json   # 强制 JSON
tct status --text   # 强制中文
tct --output json status   # 用全局选项指定格式
```

格式来源按优先级从高到低排列：

1. `--text` 或 `--json`
2. `--output auto|text|json`
3. 配置文件里的 `output`
4. 内置默认值 `auto`

`auto` 在交互式终端输出中文表格和状态面板，在管道或文件输出 JSON。写脚本和给 AI 用时加 `--json`，结果不受终端环境影响。有几个命令的输出格式固定：

- `tct env` 输出 shell 脚本，供 `eval` 使用。
- `tct completion` 输出补全脚本，供 shell 加载。
- `tct help` 输出固定文本帮助，`tct guide` 输出教程正文。
- `tct skill show` 输出 SKILL.md 正文。
- `tct mcp` 输出 JSON-RPC，供 MCP 客户端连接。
- `tct tui` 需要交互式终端，`tct tui --json` 返回面板状态快照。

终端里直接运行 `tct` 会显示简短欢迎页和下一步命令。

配置文件里的 `output` 设为 `json` 时，终端也显示 JSON。运行 `tct config set output auto` 恢复中文输出。

## 人类模式与 AI 模式

同一个程序服务两类使用者。默认设置面向人，显式开关面向机器。

| 使用者 | 入口 | 看到的内容 |
| --- | --- | --- |
| 人 | `tct tui`、`tct quickstart`、`tct status`、`tct list`、`tct plan`、`tct doctor` | 中文表格和状态面板 |
| AI | Agent Skill、`tct mcp`、`tct commands --json`、管理命令加 `--json` | JSON 文档或 MCP 工具结果 |

人看表格，机器读 JSON，两边的信息来自同一份数据。需要判断结果时人看面板里的中文短句，脚本读 `ok`、`data` 和 `error.code`。

AI 客户端按下面三种方式接入：

```bash
tct skill install --client codex      # 安装 Skill，提供流程和成本约束
tct mcp --print-config codex          # 启动 MCP 服务，提供 11 个工具
tct commands --json                   # 读取命令目录
```

Skill 和 MCP 可以同时启用。Skill 告诉 Agent 什么时候调用什么命令，MCP 提供直接调用工具的能力，`--json` 用于一次性脚本调用。

## 5 分钟最短路径

普通用户的完整路径是七步：安装、`tct init`、`tct quickstart`、`tct quickstart --yes`、`eval "$(tct env)"`、`tct tui`、`tct down`。照着下面这段依次执行即可。

```bash
go install github.com/hangone/TempCloudTunnel/cmd/tct@latest
tct init                    # 配置腾讯云凭据
tct quickstart              # 看步骤，不创建资源
tct quickstart --yes        # 检查、选型、创建、验证一次完成
eval "$(tct env)"           # 当前终端启用代理
tct tui                     # 打开面板查看状态
tct down                    # 停止代理并销毁资源
```

`tct quickstart` 列出配置凭据、检查环境、选型、创建、验证出口和清理资源的步骤，默认不访问腾讯云。`tct quickstart --yes` 依次运行 `doctor`、`plan`、`up`、`check`，创建按秒计费的抢占式实例，TTL 默认 2 小时，写成 `tct quickstart --ttl 30m --yes` 可以缩短。`tct tui` 打开面板，后续查看状态和清理资源都在这一屏完成。

想逐步确认每一步输出时，把 `tct quickstart` 和 `tct quickstart --yes` 换成这三条：

```bash
tct plan
tct up --ttl 30m
tct check
```

代理启动后验证出口：

```bash
eval "$(tct env)"
curl https://api.ipify.org
```

`up` 通常 1 到 3 分钟完成。`check` 显示的出口 IP 与 `up` 显示的实例 IP 相同。`down` 之后实例停止计费。

第一次用腾讯云时先读第 2 节的账号准备，再回来执行这几条。

## 1. 安装 tct

从源码构建：

```bash
git clone https://github.com/hangone/TempCloudTunnel.git
cd TempCloudTunnel
go mod download
go build -o tct ./cmd/tct
sudo install -m 0755 tct /usr/local/bin/tct
```

也可以用 Go 直接安装：

```bash
go install github.com/hangone/TempCloudTunnel/cmd/tct@latest
```

确认安装成功：

```bash
tct --version
```

输出类似 `tct 0.3.0`。版本号不同不影响后续步骤。

需要 Go 1.26 或更高版本。预编译版本放在 [GitHub Releases](https://github.com/hangone/TempCloudTunnel/releases)，提供 macOS 和 Linux 二进制。`tct` 本体支持 macOS 和 Linux。Windows 用户先装 WSL，在 WSL 里运行 `tct`，Windows 侧的 MCP 客户端通过 stdio 启动 WSL 里的 `tct mcp`。

## 2. 准备腾讯云账号

用主账号给 `tct` 建一个子账号，权限只覆盖这个工具要用的接口。密钥泄露时损失可控。

1. 登录腾讯云控制台，打开「访问管理」的「用户」页面，新建子用户。
2. 访问方式选「编程访问」，生成 SecretId 和 SecretKey。密钥只显示一次，当场保存。
3. 给子用户绑定下面的策略。

策略名可以写成 `TCTMinimalAccess`，选择「按策略语法创建」，粘贴这段 JSON：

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

`tct down` 删除安全组时用到 `vpc:DeleteSecurityGroup`。缺少这项权限时，清理阶段会报 `SECURITY_GROUP_DELETE_FAILED`。

## 3. 初始化凭据

运行向导：

```bash
tct init
```

向导依次询问 SecretId 和 SecretKey，然后调用腾讯云接口验证。验证通过后写入两个文件：

- `~/.config/tct/credentials.json`，权限 `0600`，保存 SecretId 和 SecretKey。
- `~/.config/tct/config.json`，权限 `0600`，保存默认参数。

成功后会提示下一步运行 `tct plan`。看到这句提示就说明配置完成。

脚本或 CI 里用非交互写法：

```bash
tct init --secret-id AKIDxxxxxxxxxxxxxxxx --secret-key xxxxxxxxxxxxxxxx --non-interactive
```

这种写法会把 SecretKey 留在 shell 历史和进程列表里。首跑用交互式 `tct init`，密钥只经过提示输入。CI 里用平台提供的加密变量，通过 `TENCENTCLOUD_SECRET_ID` 和 `TENCENTCLOUD_SECRET_KEY` 注入，不写进命令行。

只检查字段格式，不联网验证：

```bash
tct init --secret-id AKIDxxxxxxxxxxxxxxxx --secret-key xxxxxxxxxxxxxxxx --skip-verify
```

凭据文件已存在时 `tct init` 会拒绝覆盖。确认要替换时加 `--force`，这个参数同时把配置文件重置为默认值：

```bash
tct init --force
```

查看配置位置和当前值：

```bash
tct config path
tct config show
```

`config show` 只显示默认参数。腾讯云密钥放在 `credentials.json`，不会出现在这里。

常用配置改动：

```bash
tct config set region ap-guangzhou
tct config set max_hourly 0.08
tct config get region
```

`tct` 支持 `--region ap-guangzhou` 这类临时参数。配置文件适合放长期默认值，临时参数适合单次覆盖。

## 4. 查看价格和候选机型

```bash
tct plan
```

输出按小时价排序，包含地域、可用区、机型、CPU、内存、价格和库存。推荐机型在最上面，后面是其他候选。`plan` 只查价格，不创建任何资源，可以随时运行。

文本输出大致是这样：

```text
推荐:
地域   ap-guangzhou
可用区  ap-guangzhou-6
机型   S5.MEDIUM4
CPU  2
内存   4 GB
小时价  0.0625 元/小时
库存   SELL
镜像   Ubuntu Server 24.04 LTS 64bit (img-xxxxxxxx)
下一步：运行 tct up --ttl 2h 创建实例。
```

看完价格后，记住三件事：

- 每小时价格在「小时价」这一行，单位是元每小时。
- 「库存」显示 `SELL` 才能创建。
- 想限制预算，运行 `tct plan --max-hourly 0.05`。

只想看一个地域：

```bash
tct plan --region ap-shanghai
```

指定每小时价格和机型：

```bash
tct plan --max-hourly 0.05 --instance-type S5.MEDIUM4
```

列出账号能访问的地域：

```bash
tct regions
```

需要给脚本读取结构化结果时加 `--json`：

```bash
tct plan --json
```

```json
{
  "ok": true,
  "command": "plan",
  "data": {
    "recommended": {
      "region": "ap-guangzhou",
      "zone": "ap-guangzhou-6",
      "instance_type": "S5.MEDIUM4",
      "cpu": 2,
      "memory_gb": 4,
      "arch": "x86_64",
      "image_id": "img-xxxxxxxx",
      "image_name": "Ubuntu Server 24.04 LTS 64bit",
      "hourly": 0.0625,
      "stock": "SELL"
    },
    "candidates": [],
    "count": 12,
    "query_errors": [],
    "created_resources": false
  },
  "generated_at": "2026-12-13T02:00:00Z"
}
```

## 5. 创建实例并启动代理

```bash
tct up --ttl 2h
```

这条命令做五件事：

1. 状态目录里已有运行中的实例时直接复用，没有则从候选里挑最便宜的机型。
2. 创建安全组，只放行本机公网 IP 到 SSH 端口。
3. 创建 `SPOTPAID` 实例，等待分配公网 IP，记录 SSH 主机键。
4. 在本机启动 SSH 隧道和 SOCKS5 监听。
5. 写入到期时间，启动本地 watchdog，2 小时后自动执行 `down`。

终端里成功输出是一张表，包含实例 ID、公网 IP、SOCKS 地址和到期时间。记下这三项：

- 实例 ID，形如 `ins-xxxxxxxx`，`tct list` 和 `tct terminate` 会用到。
- SOCKS 地址，默认 `socks5h://127.0.0.1:1080`。
- 到期时间，到点后 watchdog 自动清理。

命令结束时会打印下一步操作，照着执行即可：

```bash
eval "$(tct env)"
tct check
tct tui
```

`tct tui` 打开面板，把实例、代理、到期时间和后续动作放在同一屏。

没有设置 `--ttl` 时实例会一直运行并持续计费。看到提示后运行 `tct down`，或者补一个 `tct up --ttl 30m` 让 watchdog 接管。

常用变体：

```bash
tct up --ttl 30m --bandwidth 20
tct up --listen-port 7891
tct up --name dev
tct up --dry-run
```

`--dry-run` 只打印将要创建的资源，不调用创建接口。`--no-proxy` 只创建实例，不启动本地 SOCKS5。

需要机器可读结果时加 `--json`：

```bash
tct up --ttl 2h --json
```

```json
{
  "ok": true,
  "command": "up",
  "data": {
    "active": true,
    "reused": false,
    "instance": {
      "id": "ins-xxxxxxxx",
      "name": "TempCloudTunnel",
      "region": "ap-guangzhou",
      "zone": "ap-guangzhou-6",
      "ip": "203.0.113.10",
      "user": "ubuntu",
      "ssh_port": 22,
      "security_group": "sg-xxxxxxxx",
      "instance_type": "S5.MEDIUM4",
      "image_id": "img-xxxxxxxx",
      "price_hour": 0.0625
    },
    "proxy": {
      "state": "running",
      "pid": 41234,
      "listen_host": "127.0.0.1",
      "listen_port": 1080,
      "ssh_host": "203.0.113.10",
      "ssh_port": 22
    },
    "socks_url": "socks5h://127.0.0.1:1080",
    "state_dir": "/Users/you/.local/state/tct",
    "host_key_fingerprint": "SHA256:xxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxx",
    "expires_at": "2026-12-13T04:01:30Z"
  },
  "generated_at": "2026-12-13T02:01:30Z"
}
```

## 6. 验证代理

先让当前终端使用代理：

```bash
eval "$(tct env)"
```

这条命令把 `ALL_PROXY`、`HTTP_PROXY`、`HTTPS_PROXY`、`NO_PROXY` 和对应的小写变量共 8 个设进当前 shell，并执行 `unset SOCKS5_PROXY` 清掉旧变量。整行原样复制到终端执行，包括 `eval` 和引号。变量只影响当前窗口，关掉终端就失效。

验证出口 IP：

```bash
curl https://api.ipify.org
```

输出应当是实例的公网 IP，与 `tct up` 显示的 IP 一致，例如：

```text
203.0.113.10
```

再确认地理位置：

```bash
curl https://ipinfo.io/json
```

`country` 和 `region` 应与实例地域对应。到这里，代理链路已经可用。

也可以让 `tct` 自己检查：

```bash
tct check
```

输出会说「代理出口正常」并给出出口 IP。看到这句就说明 SOCKS5 隧道工作正常。

其他 shell 的写法：

```powershell
tct env --shell powershell | Out-String | Invoke-Expression
```

```fish
tct env --shell fish | source
```

PowerShell 管道默认把多行输出拼成一个字符串，`Out-String` 保留换行，`Invoke-Expression` 才能逐行执行赋值语句。

代理变量使用 `socks5h://` 前缀，域名由实例侧解析。监听端只实现 SOCKS5，把值改成 `http://` 会让客户端发 HTTP `CONNECT`，连接随即断开。

不用环境变量时，也可以给单条命令加参数：

```bash
curl --socks5-hostname 127.0.0.1:1080 https://api.ipify.org
```

## 7. 进入远端 shell

```bash
tct shell
```

`tct shell` 复用现有实例，通过 SSH 打开交互式终端，窗口尺寸变化会同步到远端。退出用 `exit` 或 `Ctrl+D`。

`tct shell` 需要交互式终端。脚本里改用 `tct exec`。

## 8. 执行远程命令

```bash
tct exec -- uname -a
tct exec -- df -h
tct exec -- curl -s https://api.ipify.org
```

`--` 后面的内容原样发给远端。命令输出直接显示在终端，远端退出码作为 `tct exec` 的退出码返回。脚本里据此判断成功与否。

实时转发输出，适合长时间任务：

```bash
tct exec --stream -- apt-get update
```

限制执行时长：

```bash
tct exec --timeout 30s -- sleep 60
```

需要结构化结果时加 `--json`：

```bash
tct exec --json -- uname -a
```

```json
{
  "ok": true,
  "command": "exec",
  "data": {
    "exit_code": 0,
    "stdout": "Linux VM-0-1-ubuntu 6.8.0-45-generic ...\n",
    "stderr": "",
    "instance_id": "ins-xxxxxxxx",
    "ssh_host": "203.0.113.10",
    "ssh_user": "ubuntu",
    "command": "'uname' '-a'",
    "duration_seconds": 1
  },
  "generated_at": "2026-12-13T02:02:00Z"
}
```

远端命令返回非零退出码时，`--json` 输出的 `error.details` 里带有 `exit_code`、`stdout` 和 `stderr`：

```json
{
  "ok": false,
  "command": "exec",
  "error": {
    "code": "REMOTE_COMMAND_FAILED",
    "message": "远程命令退出码为 1。",
    "details": {
      "exit_code": 1,
      "stdout": "",
      "stderr": "cat: /nope: No such file or directory\n"
    }
  },
  "generated_at": "2026-12-13T02:00:00Z"
}
```

## 9. 查看状态

```bash
tct status
```

终端里看到的是这样：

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

中文输出里有这几项：

- 实例是否正在使用。
- 实例 ID、机型、公网 IP。
- 代理状态，正常时显示运行中。
- SOCKS 地址。
- 到期时间和 watchdog，没有设置 TTL 时这一行不显示。

状态正常时，输出末尾会给出下一步命令。代理没运行时，按提示执行 `tct restart`。没有实例时，按提示执行 `tct up --ttl 2h`。

实例被腾讯云回收后，状态里会显示云端已回收。执行 `tct down` 清理本地记录，再重新 `tct up` 创建替代实例。

查看代理日志：

```bash
tct logs
tct logs --lines 100
tct logs --follow
```

`--follow` 持续输出新日志，按 `Ctrl+C` 结束。

## 10. 打开交互面板

`tct status` 显示一次状态，`tct tui` 把状态和常用动作放在同一屏，按键就能执行。

```bash
tct tui
```

面板分成五块：

| 区域 | 内容 |
| --- | --- |
| 环境 | 配置文件路径、状态目录、凭据是否可用 |
| 实例 | 实例 ID、地域、机型、公网 IP、云端状态 |
| 代理 | 代理进程状态、监听地址、SOCKS URL |
| 计费 | 小时价、到期时间、Watchdog 状态 |
| 动作 | 创建、检查出口、打开 shell、查看日志、清理资源 |

按键表：

| 按键 | 动作 | 说明 |
| --- | --- | --- |
| `n` | 创建实例 | 连续按两次确认，执行 2 小时 TTL 的创建流程 |
| `r` | 刷新状态 | 重新读取本地、代理和云端状态 |
| `c` | 检查出口 | 通过 SOCKS5 请求出口 IP 服务 |
| `s` | 打开 shell | 退出面板进入远端 shell，离开后回到面板 |
| `l` | 查看日志 | 显示代理日志，按 `q` 返回概览 |
| `d` | 销毁实例 | 连续按两次确认，终止实例并删除代理 |
| `q` | 退出面板 | 返回普通终端 |

面板需要交互式终端。在脚本里运行 `tct tui` 会返回 `INTERACTIVE_TERMINAL_REQUIRED`，提示改用 `tct status`。只想采集面板数据时加 `--json`：

```bash
tct tui --json
```

这条命令返回面板状态快照，不进入交互界面。日常排障的顺路操作是 `tct tui` 看全局，按 `s` 进入 `tct shell`，退出后再按 `r` 刷新状态。

## 11. 只停代理或重启代理

保留云实例，只停本地 SOCKS5：

```bash
tct stop
```

用现有实例重新启动 SOCKS5：

```bash
tct restart
```

换一个本地端口：

```bash
tct restart --listen-port 1081
```

换端口后重新执行 `eval "$(tct env --listen-port 1081)"`，环境变量才会指向新端口。

## 12. 销毁资源

```bash
tct down
```

`down` 依次停止本地代理、终止实例、删除本次创建的安全组。某一步失败时会保留状态记录，再次执行会继续清理。输出会说明资源是否已经清理。

确认之后，可以再查一次本地和云端记录：

```bash
tct list
```

列表表头是「实例 ID、名称、地域、状态、公网 IP、记录来源、是否残留」。「是否残留」列显示为「是」时，表示云端有带 `ManagedBy=tct` 标签但本地没有记录的实例。核对实例 ID 后手动终止：

```bash
tct terminate --region ap-guangzhou --instance-id ins-xxxxxxxx --yes
```

清理本地记录里已经到期的实例：

```bash
tct reap --dry-run
tct reap
```

`tct reap` 只读本地状态文件，检查记录实例的到期时间。到期就执行 `down`，没有到期时间就跳过。它不扫描云端其他实例。

## 13. 看不懂输出怎么办

按下面的顺序排查，每一步都能缩小范围。

1. 运行 `tct status`。先看实例是否正在使用、代理是否运行、有没有到期时间。
2. 运行 `tct doctor`。它逐项检查 Go 运行环境、操作系统、状态目录、腾讯云凭据、腾讯云客户端、腾讯云在线验证、本地代理进程和 SOCKS5 端口，失败项后面带原因和修复建议。没有网络时加 `--offline` 跳过在线验证。
3. 运行 `tct logs --lines 100`。代理启动失败和 SSH 断开的原因都写在这里。
4. 运行 `tct guide troubleshooting`。内置排错说明按错误码列出处理办法。

`tct doctor` 的表格长这样。加 `--offline` 时跳过腾讯云在线验证这一行：

```text
结果  检查项        当前值
正常  Go 运行环境    go1.27.5
正常  操作系统       darwin/arm64
正常  状态目录       /Users/you/.local/state/tct
正常  腾讯云凭据      已配置，文件：/Users/you/.config/tct/credentials.json
正常  腾讯云客户端     已连接
正常  本地代理进程     已停止
正常  SOCKS5 端口  127.0.0.1:1080 可用
检查结果：可以使用。
下一步：运行 tct plan 查看低价机型。
```

「检查项」用中文名称，「当前值」是读取到的实际内容，失败项的后面带原因。全部正常时最后一行显示「可以使用」。

报错时终端会分三段显示：

```text
出错了：没有符合条件的可售抢占式实例。
你可以试试：放宽 --max-hourly，或去掉 --region 和 --instance-type 后重试 tct plan。
错误码：NO_SELLABLE_CANDIDATE
```

第一段说明哪里错了，第二段给出可以直接运行或修改的参数，第三段是稳定错误码。按第二段处理，处理不了就把错误码和 `tct doctor` 的输出发给维护者。完整错误码表在 [agent-integration.md](agent-integration.md)。

常见现象和处理：

- `Connection reset by peer`：代理变量前缀被改成了 `http://`。重新执行 `eval "$(tct env)"`，或直接用 `curl --socks5-hostname 127.0.0.1:1080 URL`。
- `pip` 报缺少 SOCKS 支持：先 `pip install PySocks`，再加 `--proxy socks5h://127.0.0.1:1080`。
- npm 安装卡住：`--proxy` 写成 `socks5h://127.0.0.1:1080`。
- Docker 拉镜像失败：Docker 守护进程只接受 `http://` 或 `https://` 代理。`tct` 提供 SOCKS5，需要在本机加一层 SOCKS 到 HTTP CONNECT 的转换，把转换层地址填进 Docker 设置。
- 端口被占用：`lsof -nP -iTCP:1080 -sTCP:LISTEN` 查占用进程，然后 `tct restart --listen-port 1081`。
- 另一个命令正在运行：等它结束，或给并行任务单独指定 `--state-dir`。

## 14. 给 AI 客户端装 Skill

Skill 是一份操作手册，AI 客户端在相关任务里自动读取。装好之后，Codex 和 Claude Code 会按手册里的流程调用 `tct`：先查价格，创建时带 TTL，用完执行 `down`。

查看 Skill 内容：

```bash
tct skill show
```

查看某个客户端的安装路径：

```bash
tct skill path --client codex
tct skill path --client claude
tct skill path --client agents
```

安装到用户目录：

```bash
tct skill install --client codex
tct skill install --client claude
tct skill install --client agents
```

`codex` 写入 `~/.codex/skills/tct/SKILL.md`，设置了 `CODEX_HOME` 时写入 `$CODEX_HOME/skills/tct/SKILL.md`。`claude` 写入 `~/.claude/skills/tct/SKILL.md`。`agents` 写入当前目录的 `.agents/skills/tct/SKILL.md`。

安装到当前项目，团队共享时用这个位置。加 `--project` 后，文件写到当前目录的 `.agents/skills/tct/SKILL.md`：

```bash
tct skill install --client codex --project
tct skill install --client agents --project
```

`--project` 覆盖 `--client` 的选择，结果都是项目内的 `.agents/skills/tct/SKILL.md`。`--project` 与 `--dest` 只能用一个。

装到指定文件：

```bash
tct skill install --dest ~/my-skills/tct/SKILL.md
```

`--dest` 指向目录时写入该目录下的 `SKILL.md`，指向不存在的无扩展名路径时按目录处理。文件名必须是 `SKILL.md`。

目标文件已存在时安装会停下并提示路径。确认覆盖加 `--force`：

```bash
tct skill install --client codex --force
```

装好后运行 `tct skill path --client codex` 确认位置。重启客户端，让它重新扫描 Skill 目录。

子命令的完整帮助：

```bash
tct help skill install
tct help skill path
```

需要让 AI 直接调用工具时用 MCP：

```bash
tct mcp --print-config codex
```

Skill 提供操作流程和成本约束，MCP 提供工具调用。两者可以同时启用，配置方法见 [mcp.md](mcp.md)。

## 15. 一次完整流程

```bash
tct init                          # 配置腾讯云凭据
tct quickstart                    # 只看步骤，不创建资源
tct quickstart --yes              # 检查、选型、创建、验证一次完成
eval "$(tct env)"                 # 当前终端启用代理
curl https://api.ipify.org        # 验证出口 IP
tct exec -- uname -a              # 执行远程命令
tct tui                           # 打开面板查看全局状态
tct down                          # 停止代理并销毁资源
```

已经把向导跑通的机器可以省略 `tct quickstart` 这两行，直接从 `tct init` 开始。分步执行时把 `tct quickstart --yes` 换成 `tct plan`、`tct up --ttl 2h`、`tct check`。凭据仍要先用 `tct init` 配好。

脚本和 Agent 把管理命令加上 `--json`，读取 `ok` 和 `error.code` 判断结果。标准顺序是 `quickstart -> plan -> up -> check -> exec/shell -> down`。完整契约见 [agent-integration.md](agent-integration.md)。

## 16. 费用说明

抢占式实例按秒计费，不足一分钟按实际秒数结算。价格看 `tct plan` 的「小时价」一行，单位是元每小时。

公网流量单独计费，按出流量计算。默认带宽 10 Mbps，用 `--bandwidth` 调整。入流量不计费。

腾讯云可能回收抢占式实例。回收时实例直接释放，已产生的费用照常结算。实例消失后 SSH 隧道断开，本地代理随之退出。`tct status` 会提示云端已回收，清理本地记录用 `tct down`。`tct` 不会自动重建实例。

控制成本的做法：

- 每次 `up` 都带 `--ttl`，让 watchdog 到点执行 `down`。watchdog 是本机进程，机器休眠或关机后不触发。
- 用完立刻 `tct down`，关闭终端不能停止计费。
- 用 `tct list` 清点云端实例，用 `tct reap --dry-run` 检查本地记录的到期时间。
- 在配置文件里设置 `max_hourly`，过滤高价机型。

## 17. 常见错误码

`CREDENTIALS_MISSING`：运行 `tct init`，或设置 `TENCENTCLOUD_SECRET_ID` 和 `TENCENTCLOUD_SECRET_KEY`。

`NO_SELLABLE_CANDIDATE`：放宽 `--max-hourly`，去掉 `--zone`、`--instance-type`、`--image-id`，或换地域。

`STATE_BUSY`：另一个 `tct` 命令正在运行。等它结束，或给并行任务单独指定 `--state-dir`。

`PROXY_START_FAILED`：先看端口占用和日志：

```bash
lsof -nP -iTCP:1080 -sTCP:LISTEN
tct logs --lines 50
tct restart --listen-port 1081
```

`SECURITY_GROUP_DELETE_FAILED`：等实例彻底终止后重试 `tct down`，并确认子账号有 `vpc:DeleteSecurityGroup` 权限。

`INSTANCE_TERMINATE_UNCONFIRMED`：终止请求已发出但状态未确认。运行 `tct status` 和 `tct down` 继续核对，资源记录会保留到确认完成。

MCP 客户端看不到工具时，改用绝对路径，并写明状态目录：

```toml
[mcp_servers.tct]
command = "/usr/local/bin/tct"
args = ["mcp", "--state-dir", "/Users/you/.local/state/tct"]
```

客户端配置里的路径不展开 `~`，状态目录和凭据路径都写绝对路径。
