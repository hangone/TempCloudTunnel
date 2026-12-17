# 安全实践

适用读者：准备在生产或个人设备上长期使用 `tct`，需要评估凭据、文件和网络暴露风险的用户。

完成目标：把密钥权限压到最小，把代理暴露面限制在本机，把实例生命周期控制在预算内，并避免把敏感信息写进日志和仓库。

## 1. 凭据最小权限

为 `tct` 单独创建子账号。策略只授予创建和清理临时实例所需的动作：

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
      "action": ["vpc:CreateSecurityGroupWithPolicies", "vpc:DeleteSecurityGroup"],
      "resource": ["*"]
    }
  ]
}
```

这个账号只能查看配置、创建实例、查询实例、终止实例，以及创建和删除安全组。它不能修改已有实例规格，不能操作负载均衡、数据库、对象存储。

如果账号还需要限制地域，把 `resource` 改成具体的实例和安全组 ARN。腾讯云 CVM 的资源级授权需要开启标签鉴权，按控制台提示配置。

## 2. 文件权限

以下权限要求和 `chmod` 命令适用于 macOS 和 Linux。Windows 上 `tct` 跳过 POSIX 权限位检查，文件继承所在目录的 ACL。

`tct` 写入的文件：

下表按未设置 `XDG_CONFIG_HOME` 和 `XDG_STATE_HOME` 时的默认位置列出；设置环境变量后，配置与凭据位于 `$XDG_CONFIG_HOME/tct/`，状态文件位于 `$XDG_STATE_HOME/tct/`。

| 路径 | 权限 | 内容 |
| --- | --- | --- |
| `~/.config/tct/` | `0700` | 配置与凭据目录 |
| `~/.config/tct/credentials.json` | `0600` | SecretId、SecretKey、可选 Token |
| `~/.config/tct/config.json` | `0600` | 默认参数 |
| `~/.local/state/tct/` | `0700` | 状态目录 |
| `~/.local/state/tct/state.json` | `0600` | 实例 IP、密码、代理参数 |
| `~/.local/state/tct/pending-run-*.json` | `0600` | 创建请求待确认记录，含实例密码 |
| `~/.local/state/tct/security-group-*.json` | `0600` | 临时安全组的地域和 ID 记录 |
| `~/.local/state/tct/proxy-status.json` | `0600` | 本地代理进程、监听地址和实例 ID |
| `~/.local/state/tct/watchdog.pid` | `0600` | TTL watchdog 进程、到期时间和凭据路径 |
| `~/.local/state/tct/known_hosts` | `0600` | SSH 主机键 |
| `~/.local/state/tct/proxy.log` | `0600` | 代理日志 |
| `~/.local/state/tct/proxy.log.1` | `0600` | 轮转后的代理日志 |

检查权限：

```bash
ls -ld ~/.config/tct ~/.local/state/tct
ls -l ~/.config/tct ~/.local/state/tct
```

修正：

```bash
chmod 700 ~/.config/tct ~/.local/state/tct
chmod 600 ~/.config/tct/credentials.json ~/.config/tct/config.json
chmod 600 ~/.local/state/tct/state.json ~/.local/state/tct/known_hosts \
  ~/.local/state/tct/proxy.log ~/.local/state/tct/proxy.log.1 \
  ~/.local/state/tct/proxy-status.json ~/.local/state/tct/watchdog.pid
find ~/.local/state/tct -maxdepth 1 \( -name 'pending-run-*.json' -o -name 'security-group-*.json' \) -exec chmod 600 {} +
```

macOS 和 Linux 上，`tct` 在读写配置、凭据和状态前校验目录权限。已有目录权限过宽时，命令直接拒绝并返回对应错误码：配置读写返回 `CONFIG_DIRECTORY_PERMISSIONS`，`init` 写凭据返回 `CREDENTIAL_DIR_PERMISSIONS_FAILED`，加载凭据返回 `CREDENTIAL_DIR_PERMISSIONS`，状态写操作返回 `STATE_DIR_PERMISSIONS_FAILED`。新建目录权限为 `0700`，配置文件、凭据文件和状态文件权限为 `0600`。`tct doctor` 同时把权限过宽或不可写的目录标为失败；权限过宽时 `state_dir` 检查项的 `error` 为「状态目录权限是 XXXX，需要 0700」，运行 `chmod 700` 修正。状态文件权限异常返回 `STATE_PERMISSIONS_INSECURE`。

读取配置文件和凭据文件时要求路径是普通文件。符号链接、目录和特殊文件都会被拒绝：配置路径返回 `CONFIG_FILE_NOT_REGULAR`，凭据路径返回 `CREDENTIAL_FILE_NOT_REGULAR`。

临时凭据的 Token 通过 `--token` 写入 `credentials.json` 的 `Token` 字段，也可以通过 `TENCENTCLOUD_SESSION_TOKEN` 或 `TENCENTCLOUD_TOKEN` 环境变量提供。Token 和 SecretKey 按相同规则保护，不写入日志、终端输出和提交记录。

状态文件里的实例密码只用于 SSH 连接。`tct status`、`tct list`、`tct doctor` 和 `tct tui` 的终端输出不展示密码，`tct tui --json` 返回的面板快照同样不含密码。macOS 和 Linux 上状态文件保存在 `0600` 权限下，Windows 上继承目录 ACL；读取密码需要直接访问该文件。

## 3. known_hosts

首次连接实例时，`tct` 记录 SSH 主机键到状态目录的 `known_hosts`。后续连接只接受同一主机键。

主机键不匹配时连接直接失败，错误信息包含期望和实际的 SHA256 指纹。这种情况通常说明公网 IP 被新实例复用，旧记录需要删除。

查看已记录的主机键：

```bash
cat ~/.local/state/tct/known_hosts
```

不要为了避免报错而关闭主机键校验。`--accept-new-host-key` 只允许首次记录，不允许替换已有记录。

## 4. 代理只监听回环

`tct` 只在本机提供 SOCKS5，出口流量经 SSH 隧道到实例再转发。代理进程在启动前校验监听地址，非回环地址直接拒绝。SOCKS5 监听只支持 TCP CONNECT，默认最多 128 个并发连接，连接空闲 10 分钟后关闭；单方向半关闭时保留另一方向继续传输，直到另一端结束或空闲超时。

保持默认值：

```bash
tct up
```

`--listen-host` 只接受回环地址，例如 `127.0.0.1` 或 `::1`。填 `0.0.0.0` 或局域网 IP 会返回 `LISTEN_HOST_INVALID`，代理不会启动。

需要局域网共享时，在本机另起一层转发，把远端来源接到 `127.0.0.1:1080`。转发层自行负责访问控制和来源限制，`tct` 不提供这项能力。

验证监听范围：

```bash
lsof -nP -iTCP:1080 -sTCP:LISTEN
```

输出中的地址应为 `127.0.0.1:1080` 或 `[::1]:1080`。

`tct env` 生成 `ALL_PROXY`、`HTTP_PROXY`、`HTTPS_PROXY`、`NO_PROXY` 及其小写形式共八个变量，代理变量都是 `socks5h://` 值，指向同一个回环端口，同时清除继承来的 `SOCKS5_PROXY`：sh、bash、zsh 使用 `unset SOCKS5_PROXY`，fish 使用 `set -e SOCKS5_PROXY`，PowerShell 和 pwsh 使用 `Remove-Item Env:SOCKS5_PROXY -ErrorAction SilentlyContinue`。把代理变量改成 `http://` 不会让代理多开一个端口，只会让客户端发 HTTP `CONNECT` 并被断开。

自动创建的安全组带 `ManagedBy=tct`、`Purpose=socks5` 和 `TCTRunID` 标签，出站规则端口为 `all`。云侧安全组默认对 `0.0.0.0/0` 开放 SSH 端口，任何公网地址都能连接该端口。需要限制来源时传 `--ssh-source` 指定本机公网 IPv4 或 CIDR，传 `--ssh-source auto` 让工具自动查询本机公网 IPv4。

macOS 上未传 `--ssh-bind-address` 时，`tct` 自动从 `en0`、`en1` 通过 `ipconfig getifaddr` 选择非回环 IPv4 作为 SSH 出站绑定，显式参数优先。切换 Wi-Fi 或网卡地址变化后运行 `tct restart` 更新绑定。这个绑定避免系统路由选中 `utun0` 导致 SSH 握手超时。

## 5. 共享机器风险

同一台机器上的其他用户可以读取你的进程命令行和部分环境变量。

Linux 上代理校验每个 TCP 连接的对端 UID 与当前进程一致，拒绝其他 UID 的连接。macOS 和 Windows 内核对 TCP 套接字不提供对端凭证，代理依赖回环监听隔离本机其他用户；非 TCP 连接放行。

降低风险的做法：

- 机器上使用独立系统账号运行 `tct`。
- 用文件保存凭据，避免把密钥写进 shell 配置或环境变量。
- 不在共享会话里执行 `tct config show` 或 `cat state.json`。
- 使用完执行 `tct down`，再退出登录。

## 6. TTL 与 down

`tct` 默认不设置 TTL。不传 `--ttl` 的实例不会自动过期，会一直计费到执行 `down`。每次 `up` 都显式传 `--ttl`，按任务长度设置：

```bash
tct up --ttl 2h
```

到期后本地 watchdog 执行 `down`，停止代理、终止实例、删除安全组。watchdog 依赖本机进程存活，机器休眠或关机后不会触发，所以还要保留手动 `down` 的习惯。

巡检命令：

```bash
tct list
tct reap
```

`list` 标出云端存在但当前状态目录没有记录的 orphan 实例，这些实例会持续计费。发现后执行：

```bash
tct terminate --region ap-guangzhou --instance-id ins-xxxxxxxx --yes
```

`tct terminate` 始终要求实例带 `ManagedBy=tct` 标签，本地状态匹配也照样校验，缺少标签时返回 `INSTANCE_NOT_MANAGED`。云端终止接口返回 `Pending` 时，工具每 2 秒重试，直到成功或 2 到 4 分钟超时；云端状态为 `TERMINATED`、`TERMINATING` 或查询不到时，终止请求按成功处理。实例开启销毁保护时返回 `INSTANCE_PROTECTED`。

## 7. 日志脱敏

`proxy.log` 记录 SSH 和代理事件。日志不写 SecretKey，不写实例密码。

查看日志时避免把整段内容贴到公开渠道：

```bash
tct logs --lines 50
```

提交问题前删除公网 IP、实例 ID 和主机键指纹。

`proxy-status.json` 含进程号和实例 ID，属于运行信息，不要公开。

## 8. 终端输出与 TUI

终端默认输出服务人类阅读，数据来源与 JSON 相同。状态面板和表格渲染实例字段时只取 ID、名称、地域、IP、机型和价格，密码留在状态文件里。

`tct tui` 是交互式控制面板，显示环境、凭据状态、实例、代理、SOCKS URL、到期时间和快捷键动作。面板不显示 SecretKey，也不显示实例密码。`tct tui --json` 返回同一份数据的结构化快照，包含 `ready`、`hints`、`status`、`config_path`、`state_dir`、`credentials` 和 `actions` 七个字段；`data.ready` 等同于 `data.status.active`，`status` 里的 `instance`、`proxy`、`cloud`、`socks_url`、`watchdog` 与 `tct status --json` 的 `data` 同构，同样不含密码。

输出模式按优先级决定：`--json` 或 `--text`、`--output auto|text|json`、配置文件 `output`、内置 `auto`。`auto` 在终端输出中文表格和面板，在管道或文件里输出 JSON。

共享屏幕、录屏或远程协助时，面板里的公网 IP、实例 ID 和状态目录路径会显示在屏幕上。需要隐藏这些信息时关闭面板，改用 `tct doctor --offline` 检查本地配置。转发输出前删除 SecretId、SecretKey、公网 IP 和实例 ID。

面板需要交互式终端。通过管道运行 `tct tui` 返回 `INTERACTIVE_TERMINAL_REQUIRED`，脚本改用 `tct status --json` 或 `tct tui --json`。

## 9. 不要提交 .tct

项目级凭据目录是当前工作目录下的 `.tct/`。项目级 `.tct/credentials.json` 默认关闭，不在凭据搜索范围内；设置 `TCT_ALLOW_PROJECT_CREDENTIALS=1`（也接受 `true`、`yes`、`on`）后才会读取该文件，未设置且文件存在时，凭据缺失错误在 `project_file` 字段给出路径。把 `.tct/` 加入忽略列表：

```bash
printf '\n.tct/\n' >> .gitignore
```

检查仓库里是否误提交：

```bash
git ls-files | grep -E '(^|/)\.tct/'
```

发现后从版本历史移除，并立即在腾讯云控制台轮换密钥。

全局忽略也可以，在 `~/.config/git/ignore` 中写一行 `.tct/`。

## 10. Agent 与 MCP

Agent 和 MCP 进程继承启动用户的权限，能创建和销毁实例。

- 给 Agent 使用的密钥单独创建，并且只授予最小权限策略。
- 在 Agent 的 system prompt 中强制 `--ttl` 和结束时 `down`。
- MCP 客户端里限制可调用的工具，保留 `plan`、`status`、`down`，按需开放 `up`。
- 不把 `state.json` 原文或凭据文件暴露给模型；MCP 的 `tct://state` 只返回 `instanceViewOf` 生成的脱敏实例视图，不含密码字段。

## 11. 回收与残留

抢占式实例被回收后，云端资源消失，安全组可能残留。`down` 会清理本次创建的安全组。

定期检查：

```bash
tct list
tct down
```

`down` 在没有状态文件时也会清理本地记录的孤儿安全组。清理失败会保留记录，下次继续。

## 12. 安全检查清单

- 子账号只绑定最小权限策略。
- macOS 和 Linux 上，配置目录、凭据目录和状态目录权限 `0700`，配置文件、凭据文件和状态文件权限 `0600`；已有过宽目录先执行 `chmod 700`。Windows 上文件继承目录 ACL。
- 代理监听 `127.0.0.1`。
- 每次 `up` 都显式传 `--ttl`。不传 `--ttl` 的实例不会自动过期。
- 任务结束执行 `down`。
- `.tct/` 在忽略列表里。
- 公开分享前删除密钥、密码、IP 和指纹。
