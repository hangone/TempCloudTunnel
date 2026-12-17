# 排错手册

适用读者：运行 `tct` 时遇到失败，需要按错误码找到具体原因和修复命令的用户。

完成目标：从 JSON 的 `error.code` 出发，定位问题，执行最少的修复动作，恢复或干净销毁资源。

## 1. 先看现状

```bash
tct --version
tct doctor
tct status
tct tui
```

`doctor` 返回逐项检查结果，`status` 显示本地代理和云端实例是否一致，`tui` 把两者和常用动作放在同一屏。多数问题在这几步就能看出来。

`doctor` 按 `go`、`platform`、`config_dir`、`config_file`、`state_dir`、`credentials`、`cloud_client`、`credentials_online`、`proxy_status`、`default_port` 的顺序返回检查项，`credentials_online` 在凭据可用且未传 `--offline` 时返回，`config_file` 缺失时使用默认配置并写入 `warning`。

查看错误详情：

```bash
tct status --text
tct doctor --text
```

失败时终端依次输出「出错了」「下一步」「错误码」，之后可能追加远端执行或清理详情。错误码位于详情之前，需要完整结构时加 `--json`。

输出模式按优先级决定：`--json` 或 `--text`、`--output auto|text|json`、配置文件 `output`、内置 `auto`。`auto` 在终端输出中文表格和状态面板，在管道或文件里输出 JSON。

## 2. 凭据缺失

错误码：`CREDENTIALS_MISSING`。

症状：需要云端资源的命令失败，`details.searched_files` 列出检查过的路径。`list` 和 `doctor` 仍返回成功结果并带 `credentials_error`。`status` 有本地实例记录时仍返回成功结果，保留本地快照，`cloud.state` 为 `UNKNOWN`，并带 `credentials_error`；本地没有实例记录时返回空快照，`cloud.state` 和 `cloud.present` 为 `null`，`cloud.reclaimed` 为 `false`，响应不带 `credentials_error`。

原因：环境变量没有设置，配置文件也不存在。

修复：

```bash
tct init
```

非交互写入：

```bash
tct init --secret-id AKIDxxxxxxxxxxxxxxxx --secret-key xxxxxxxxxxxxxxxx --non-interactive
```

临时使用环境变量：

```bash
export TENCENTCLOUD_SECRET_ID=AKIDxxxxxxxxxxxxxxxx
export TENCENTCLOUD_SECRET_KEY=xxxxxxxxxxxxxxxx
export TENCENTCLOUD_SESSION_TOKEN=xxxxxxxxxxxxxxxx
```

`TENCENTCLOUD_SESSION_TOKEN` 只在临时凭据场景设置。

## 3. 权限不足

错误码：`REGION_SCAN_FAILED`、`INSTANCE_CREATE_FAILED`、`SECURITY_GROUP_DELETE_FAILED`，`details` 里带腾讯云 API 的 `UnauthorizedOperation` 或 `AuthFailure`。权限不足导致单地域查询失败时，该地域错误写入 `details.query_errors`，条目错误码为 `REGION_SCAN_FAILED`；全部地域无候选时，`plan` 顶层返回 `NO_SELLABLE_CANDIDATE`；`up` 扫描候选时要求结果完整，部分地域失败返回 `REGION_SCAN_INCOMPLETE`；顶层 `REGION_SCAN_FAILED` 对应整体扫描失败、没有可扫描地域或扫描上下文取消。

症状：查询地域成功，查询机型或创建实例失败。

原因：子账号缺少 CVM 或 VPC 动作。

修复：给子账号补最小权限策略。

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

补完权限后重试：

```bash
tct plan --text
```

## 4. 地域不可用

错误码：`REGION_UNAVAILABLE`。

症状：指定 `--region` 后立刻失败，`details.region` 是传入的地域。

原因：账号没有开通该地域，或地域代码拼错。

修复：列出可访问地域，改用其中之一。

```bash
tct regions
tct plan --region ap-guangzhou
```

## 5. 暂无合适可售机型

错误码：`NO_SELLABLE_CANDIDATE`。

症状：`plan` 或 `up` 返回空候选，`details.query_errors` 列出各地域的扫描结果。

原因：价格上限过低、指定的可用区或机型无库存、区域整体缺货。

修复：放宽条件。

```bash
tct plan --max-hourly 0.2
tct plan --region ap-guangzhou
tct plan
```

去掉 `--zone`、`--instance-type`、`--image-id`，让工具自动筛选。

## 6. 镜像不兼容

错误码：`IMAGE_INCOMPATIBLE`。

症状：用了 `--image-id`，返回该镜像与所有可售机型不兼容。

原因：镜像架构与机型架构不一致，或该镜像在目标地域不可用。

修复：去掉 `--image-id` 使用自动选择，或换成匹配架构的官方 Ubuntu 镜像。

```bash
tct plan --region ap-guangzhou
tct up --region ap-guangzhou
```

## 7. 安全组删除失败

错误码：`SECURITY_GROUP_DELETE_FAILED`。

症状：`down` 已终止实例，但清理安全组时报错，`details` 带安全组 ID。

原因：安全组仍被其他实例引用，或子账号缺少 `vpc:DeleteSecurityGroup`。

修复：先确认没有其他实例使用该安全组，再重试。

```bash
tct down --text
tct list
```

在腾讯云控制台删除残留安全组后，执行：

```bash
tct down
```

## 8. 状态目录被锁

错误码：`STATE_BUSY`。

症状：命令立即失败，提示状态目录正在被另一个进程使用。

原因：另一个 `tct` 进程正在执行写操作。锁由 `flock` 持有，进程退出后自动释放。

修复：确认没有正在运行的 `tct` 进程，再重试。

```bash
ps aux | grep '[t]ct'
```

锁文件位于状态目录，里面的内容是空文件，删除它不会释放锁：

```bash
ls -la ~/.local/state/tct
```

确认没有 `tct` 进程后直接重试命令。需要并行运行时，给每个命令传不同的 `--state-dir`。

## 9. 端口被占用

错误码：`PROXY_START_FAILED`。

症状：`up` 创建实例后代理启动失败或 SSH 在等待窗口内未就绪，`up` 保留实例并返回错误。

原因：1080 端口被其他程序占用，或实例 sshd 初始化超过等待窗口。

修复：换端口或释放端口。

```bash
lsof -nP -iTCP:1080 -sTCP:LISTEN
tct up --listen-port 7891
```

通过 MCP 调用 `up` 时同样传 `listen_port`，或者在 `config.json` 里修改 `listen_port`，让工具默认使用空闲端口。已经创建的实例用 `tct restart --listen-port 7891` 换端口。需要清理时运行 `tct down`。

## 10. SSH 主机键不匹配

错误码：`SSH_CONNECT_FAILED`，`message` 含 `SSH 主机键不匹配`。

症状：同一个公网 IP 换过实例后连接被拒绝。

原因：`known_hosts` 里记录了旧实例的主机键，IP 被新实例复用。

修复：删除状态目录 `~/.local/state/tct/known_hosts` 中该主机的记录。

```bash
ssh-keygen -R 203.0.113.10 -f ~/.local/state/tct/known_hosts
```

非 22 端口的主机记录写成 `[IP]:PORT` 形式，例如 `ssh-keygen -R '[203.0.113.10]:2222' -f ~/.local/state/tct/known_hosts`。`ssh-keygen -R` 会把删除的记录备份为同目录的 `.old` 文件。删除后重试：

```bash
tct restart
```

## 11. 实例被回收

错误码：无。`status` 查到云端实例状态为 `NOT_FOUND`、`TERMINATED` 或 `LAUNCH_FAILED` 时返回 `cloud.present: false` 和 `cloud.reclaimed: true`，`cloud.state` 为对应状态，查询不到实例时为 `NOT_FOUND`；查到实例且状态为其他值时返回 `cloud.present: true` 和 `cloud.reclaimed: false`。

症状：代理断开，`tct logs` 显示 SSH 连接关闭。

原因：抢占式实例被腾讯云回收。

修复：重新创建实例。

```bash
tct down
tct up --ttl 1h
```

## 12. 代理启动失败

错误码：`PROXY_START_FAILED`、`PROXY_PID_UNVERIFIED`。

症状：`status` 里 `proxy.state` 是 `failed` 或 `stopped`，`last_error` 有具体原因。

原因：端口占用、SSH 不通、SSH 就绪超过等待窗口、状态目录权限错误。

`up` 和 `tct exec` 在 `--wait-timeout`（默认 `12m`）内每 3 秒重试 SSH 连接，每次重试写入 `proxy.log`。等待超时后实例保留，修复网络或端口后用 `tct restart` 重试。

macOS 和 Linux 上目录权限过宽时，配置读写返回 `CONFIG_DIRECTORY_PERMISSIONS`，`init` 写凭据返回 `CREDENTIAL_DIR_PERMISSIONS_FAILED`，加载凭据返回 `CREDENTIAL_DIR_PERMISSIONS`，状态写操作返回 `STATE_DIR_PERMISSIONS_FAILED`；运行 `chmod 700` 修正对应目录。Windows 上跳过 POSIX 权限位检查，文件继承目录 ACL。

需要代理的 `tct check` 发现代理未运行时返回 `PROXY_NOT_RUNNING`，按提示运行 `tct up` 或 `tct restart`。

修复：按顺序检查。

```bash
tct doctor
tct logs --lines 50
tct stop
tct restart
```

仍然失败时重建实例：

```bash
tct down
tct up --ttl 1h
```

### macOS utun0 导致 SSH 超时

症状：macOS 上连接实例时返回 `SSH_CONNECT_FAILED`，`proxy.log` 出现 `Connection timed out during banner exchange`。

原因：系统路由经过 `utun0` 时，SSH 出站连接无法到达实例。

修复：显式绑定 Wi-Fi 网卡地址。`tct` 在 macOS 上未传 `--ssh-bind-address` 时已经自动从 `en0`、`en1` 选择非回环 IPv4，显式参数优先：

```bash
tct up --ssh-bind-address $(ipconfig getifaddr en0)
tct restart --ssh-bind-address $(ipconfig getifaddr en0)
```

切换 Wi-Fi 或网卡地址变化后，运行 `tct restart` 更新绑定。

## 13. 客户端连不上代理

错误码：`PROXY_CHECK_FAILED`，或客户端报 `curl: (56) Recv failure: Connection reset by peer`。

症状：`tct status` 显示 `proxy.state: running`，`curl` 或包管理器仍然失败。

原因一：代理变量写成了 `http://127.0.0.1:1080`。`tct` 的监听端只实现 SOCKS5，收到 HTTP `CONNECT` 直接断开。用 `tct env` 的默认值，`ALL_PROXY`、`HTTP_PROXY`、`HTTPS_PROXY` 及其小写形式共六个变量都是 `socks5h://`，同时清除继承来的 `SOCKS5_PROXY`：

```bash
eval "$(tct env --shell sh)"
curl https://api.ipify.org
```

原因二：客户端不认 SOCKS 代理变量。curl 可以显式指定：

```bash
curl --socks5-hostname 127.0.0.1:1080 https://api.ipify.org
tct check
```

原因三：pip 缺 PySocks。报错是 `Missing dependencies for SOCKS support`，先装依赖：

```bash
pip install PySocks
pip install --proxy socks5h://127.0.0.1:1080 requests
```

原因四：Docker 守护进程只接受 HTTP 代理。`socks5h://` 地址填进 Docker 代理设置不生效，需要本机加一层 SOCKS 到 HTTP CONNECT 的转换。

验证代理本身是否可用：

```bash
tct check
tct logs --lines 50 --text
```

`tct check` 返回 `exit_ip` 说明代理链路正常，问题在客户端配置。

## 14. MCP 无响应

症状：客户端里看不到工具，或调用超时。

原因：客户端找不到二进制、凭据缺失、stdout 被污染。

修复：先在终端单独验证。

```bash
which tct
tct doctor
printf '%s\n' '{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-11-25","capabilities":{},"clientInfo":{"name":"manual","version":"1"}}}' | tct mcp
```

服务支持协议版本 `2024-11-05`、`2025-03-26`、`2025-06-18`、`2025-11-25`，客户端传入受支持版本时回显该版本；未提供版本或传入其他版本时返回 `2025-11-25`。`tools/list` 返回 15 个工具。

客户端配置改用绝对路径：

```toml
[mcp_servers.tct]
command = "/usr/local/bin/tct"
args = ["mcp", "--state-dir", "/Users/you/.local/state/tct"]
```

## 15. 超时

错误码：`INSTANCE_READY_FAILED`、`INSTANCE_NOT_READY`、`REMOTE_COMMAND_TIMEOUT`。

症状：实例创建后在时限内没就绪，或远端命令超时。

原因：地域负载高、镜像初始化慢、SSH 就绪超过等待窗口、命令耗时超过限制。

`--wait-timeout` 覆盖实例创建、公网 IP 获取、SSH 就绪和代理启动。等待超时且实例处于非终态时，实例保留并带 `details.instance_preserved: true`，用 `tct status` 查看云端状态，`tct restart` 重试启动代理，`tct down` 清理资源；实例处于 `LAUNCH_FAILED`、`TERMINATED` 或云端不存在时自动清理实例和安全组，清理失败带 `details.cleanup_error`。

修复：放宽超时。

```bash
tct up --wait-timeout 20m
tct exec --timeout 10m -- apt-get update
```

`tct exec --timeout 30s` 超时后返回 `REMOTE_COMMAND_TIMEOUT`，响应带 `timed_out: true`，`stdout`、`stderr`、`duration_seconds`、`exit_code`、`instance_id`、`ssh_host`、`ssh_user` 和 `command` 保留超时前的状态，文本模式同样展示这部分内容；加 `--stream` 时输出已实时写入终端，详情中的 `stdout` 和 `stderr` 为空。远端进程可能仍在运行。需要长期运行的任务用 `nohup` 放到后台：

```bash
tct exec -- bash -lc 'nohup long-job > /tmp/job.log 2>&1 &'
```

## 16. 参数错误

错误码：`ARGUMENT_INVALID`、`LISTEN_PORT_INVALID`、`REMOTE_COMMAND_REQUIRED`。

症状：命令还没访问云 API 就失败，退出码为 `2`。

原因：命令名拼错、端口越界、`exec` 没写命令。

修复：查看帮助和命令目录。

```bash
tct --help
tct up --help
tct commands
```

`exec` 的命令必须放在 `--` 后面：

```bash
tct exec -- uname -a
```

## 17. 终端一直显示 JSON

症状：在终端里运行 `tct status`、`tct list`、`tct doctor`，看到的是 JSON 字段，没有中文表格。

原因一：配置文件里的 `output` 被设成 `json`。`tct` 会在 stderr 提示「当前配置把输出固定为 JSON」。

修复：恢复自动判断。终端是 TTY 时输出中文表格，管道和文件仍然输出 JSON。

```bash
tct config set output auto
tct config get output
```

原因二：当前命令带上了 `--json`，或者 shell 别名固定了输出选项。

修复：去掉 `--json`，检查别名。

```bash
type tct
tct status --output text
```

`--output text` 只在本次调用生效。优先级从高到低是 `--json` 或 `--text`、`--output`、配置文件 `output`、内置 `auto`。`--json` 优先于 `--output text`，同时存在时仍然输出 JSON。

原因三：stdout 被重定向到管道或文件。`auto` 判断 stdout 不是终端，按设计输出 JSON。

修复：直接在终端运行，或加 `--output text`。

## 18. TUI 无法启动

症状：运行 `tct tui` 后立即退出，或提示 `INTERACTIVE_TERMINAL_REQUIRED`。

原因一：stdin 或 stdout 不是终端。在脚本、CI、`cron`、stdout 通过管道或文件重定向，以及 `ssh` 未分配 TTY 时运行，都会触发这个错误。

修复：改在交互式终端运行，或改用下面两条命令。

```bash
tct status
tct tui --json
```

`tct status` 输出一次中文状态面板，`tct tui --json` 返回面板状态快照，包含 `ready`、`hints`、`status`、`config_path`、`state_dir`、`credentials` 和 `actions` 七个字段；`data.ready` 等同于 `data.status.active`，表示当前实例可用且代理运行中。Agent 和脚本用 `--json` 版本，读取 `data.status` 中的 `instance`、`proxy`、`cloud`、`socks_url` 和 `watchdog`。

原因二：远端 `ssh` 会话没有分配伪终端。

修复：加 `-t` 重新连接。

```bash
ssh -t user@host 'tct tui'
```

在远端机器上直接运行 `tct tui` 时，当前终端就是伪终端。通过 `ssh host 'tct tui'` 这种一次性命令方式运行时没有伪终端，改用 `ssh -t`。

原因三：当前终端不支持 raw 模式，返回 `TERMINAL_RAW_FAILED`。

修复：换一个常见终端程序，或改用 `tct status` 查看单次状态。面板的按键读取需要 raw 模式，普通管道和重定向环境无法提供。

## 19. 收集诊断信息

提交问题时附上：

```bash
tct --version
tct doctor
tct status
tct tui --json
tct logs --lines 100
tct list
```

删除 SecretId、SecretKey、实例密码和公网 IP 后再粘贴。

## 20. 实例保护与快速开始失败

错误码：`INSTANCE_NOT_MANAGED`、`INSTANCE_PROTECTED`、`INSTANCE_RESTRICTED`、`INSTANCE_OPERATION_FAILED`、`QUICKSTART_FAILED`。

`INSTANCE_NOT_MANAGED` 表示目标实例没有 `ManagedBy=tct` 标签。`tct terminate` 始终校验这个标签，本地状态匹配也照样校验，缺少标签时直接拒绝终止。

`INSTANCE_PROTECTED` 表示实例开启了销毁保护。`down` 和 `terminate` 会保留状态并拒绝终止。在腾讯云控制台关闭销毁保护，或等保护过期后重试：

```bash
tct down
tct terminate --region ap-guangzhou --instance-id ins-xxxxxxxx --yes
```

`TerminateInstance` 返回 `Pending` 时，工具每 2 秒重试，直到成功或 2 到 4 分钟超时。云端状态为 `TERMINATED`、`TERMINATING` 或查询不到时，终止请求按成功处理；`WaitForTerminated` 以查询不到、`TERMINATED` 或 `LAUNCH_FAILED` 确认终止完成。

`INSTANCE_RESTRICTED` 表示实例处于受限状态，`INSTANCE_OPERATION_FAILED` 表示实例最近一次操作失败。查看腾讯云控制台的实例状态和操作记录，处理完成后重试 `tct up`。

`QUICKSTART_FAILED` 表示 `quickstart --yes` 的某个步骤失败，已经创建的实例保留。读取 `error.details.steps` 中失败的步骤，按该步骤对应的错误码单独处理，或运行 `tct down` 清理资源。
