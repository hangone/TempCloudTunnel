# 开一台腾讯云临时服务器

TCL 原项目是腾讯云竞价实例监听器，仓库地址 `https://github.com/ProbiusOfficial/TCL`。原 `main.py` 是交互式菜单，创建实例后直接开 SSH，不适合 agent 调用。这里用 `docs/legacy_tcl_temp_server.py` 保留它的创建流程，改成一条命令创建、轮询公网 IP、写状态文件，再单独销毁。

## 准备一次

- 腾讯云账号有余额，建议 5 元以上。CAM 子账号至少有 CVM 和 VPC 权限。
- 依赖装在 `tcl-temp/venv`：

```bash
uv venv tcl-temp/venv
uv pip install --python tcl-temp/venv/bin/python tencentcloud-sdk-python-cvm tencentcloud-sdk-python-vpc
```

- 凭据放 `tcl-temp/cred.json`，只放 SecretId 和 SecretKey：

```json
{"SecretId":"<SecretId>","SecretKey":"<SecretKey>"}
```

这个文件不要提交到仓库，不要贴到聊天里。

## 创建

先查所有可用地域有没有 `RUNNING` 状态的 `tcl-*` 开头主机，有就打印复用信息并退出，没有才创建：

```bash
tcl-temp/venv/bin/python temp/list_all.py | awk '$3 ~ /^tcl-/'
```

`temp/list_all.py` 读取同目录的 `temp/cred.json`；`docs/legacy_tcl_temp_server.py` 默认读取 `tcl-temp/cred.json`，两个凭据文件分别保存。

输出 `ERR` 或退出码非 0 表示有地域查询失败，不能当成“没有主机”，禁止继续创建。`create` 自己也会做同样的检查，任何地域查询失败时直接退出。

发现 `RUNNING` 的 `tcl-*` 实例时，脚本打印实例 ID、名称、状态、IP 和地域，随后输出 `reuse` 行并退出，SSH 隧道由后续连接步骤单独建立。`--dry-run` 遇到已有实例时打印列表后继续输出候选和价格。脚本使用单一状态文件 `tcl-temp/tcl-temp-instance.json`，密码保存在该文件。只有所有地域都没有 `RUNNING` 实例时才创建，实例名必须以 `tcl-` 开头。

创建命令（地域、可用区、机型、镜像由脚本自动选）：

```bash
tcl-temp/venv/bin/python docs/legacy_tcl_temp_server.py create \
  --cred tcl-temp/cred.json \
  --name tcl-temp
```

脚本遍历 `DescribeRegions` 返回的所有地域，用 `DescribeZoneInstanceConfigInfos` 取可售 `SPOTPAID` 机型的每小时价格，按 `Price.UnitPriceDiscount` 升序取最低价；同价时优先库存充足的可用区。再按机型架构选官方 Ubuntu 镜像：Intel/AMD 用 x86_64，Ampere 用 arm，优先 22.04。需要固定时用 `--region`、`--zone`、`--instance-type`、`--image-id` 覆盖。

`--dry-run` 只查询候选和价格，不创建资源：

```bash
tcl-temp/venv/bin/python docs/legacy_tcl_temp_server.py create \
  --dry-run
```

脚本做五件事：

1. 查所有地域的 `tcl-*` 实例；发现 `RUNNING` 实例时打印信息并退出，`--dry-run` 则继续列出候选。
2. 取最低价的可售竞价机型，按架构选 Ubuntu 镜像，创建放行 22 端口的安全组，来源默认 `0.0.0.0/0`；`--security-group-id` 可复用已有安全组，需同时给 `--region`。
3. 用 `SPOTPAID` 创建实例并生成随机密码；某机型创建失败时按价格顺序继续尝试后面的候选，最多 15 个。
4. 轮询 `DescribeInstances` 拿到公网 IP；实例创建成功后等待公网 IP 的时限为 300 秒，超时会终止该实例并退出命令。
5. 把实例 ID、地域、可用区、机型、镜像、小时价、密码和安全组 ID 写到 `tcl-temp/tcl-temp-instance.json`，权限 600。

创建成功后终端会打印实例 ID、公网 IP、状态文件路径和 SSH 命令。密码只写状态文件：

```bash
jq -r '.ip, .password' tcl-temp/tcl-temp-instance.json
```

## 连接

密码从状态文件读，用状态目录下的 `tcl-temp/known_hosts` 记录主机键：

```bash
export SSHPASS="$(jq -r .password tcl-temp/tcl-temp-instance.json)"
sshpass -e ssh -o PreferredAuthentications=password -o PubkeyAuthentication=no \
  -o StrictHostKeyChecking=accept-new \
  -o UserKnownHostsFile=tcl-temp/known_hosts \
  ubuntu@<公网 IP>
```

首次连接 `accept-new` 把主机键写进该文件，后续连接按已记录的主机键校验。能访问控制台时再核对指纹。不要用 `StrictHostKeyChecking=no` 关闭校验。

## 代理（1080）

临时服务器的主要用途是当出口 IP。本地起 SSH SOCKS5，监听 `127.0.0.1:1080`：

```bash
export SSHPASS="$(jq -r .password tcl-temp/tcl-temp-instance.json)"
sshpass -e ssh -b "$(ipconfig getifaddr en0)" -D 127.0.0.1:1080 -N \
  -o ExitOnForwardFailure=yes -o ServerAliveInterval=30 -o ServerAliveCountMax=3 \
  -o StrictHostKeyChecking=accept-new \
  -o UserKnownHostsFile=tcl-temp/known_hosts \
  -o PreferredAuthentications=password -o PubkeyAuthentication=no \
  ubuntu@<公网 IP>
```

`-b` 不能省。本机默认路由在 `utun0`，到腾讯云 22 端口的 TCP 能完成握手但收不到 SSH banner，表现为 `Connection timed out during banner exchange`；绑定 en0 的地址后正常。en0 地址变化（换 Wi-Fi、热点重连）后隧道要重启。

验证：

```bash
lsof -nP -iTCP:1080 -sTCP:LISTEN
curl -sS --socks5-hostname 127.0.0.1:1080 'http://ip-api.com/json/?fields=query'
```

输出应是实例公网 IP。只做出口自检，不要拿它探测项目目标；目标请求按项目自己的代理规则走。

`sshpass` 包装进程可能先退出而 `ssh` 继续运行，以 1080 是否在监听为准。需要托管时执行：

```bash
o2ctl services add tcl-socks <ssh pid>
```

## 销毁

确认不再需要后执行：

```bash
tcl-temp/venv/bin/python docs/legacy_tcl_temp_server.py terminate \
  --cred tcl-temp/cred.json \
  --state tcl-temp/tcl-temp-instance.json
```

这条命令只会销毁状态文件里记录的那台实例。销毁前先用上面的 `tcl-*` 检查确认状态文件对应的实例确实存在，避免误用历史状态文件。

## 和原 TCL 的区别

- 原 `main.py` 是交互式菜单，选择 1 后会连续开两次 SSH；脚本把创建、等待、状态落盘和销毁拆开，非交互执行。
- 原 `describe_instances` 的等待分支引用未定义的 `instance_id`，实例还没拿到公网 IP 时会抛 `NameError`；脚本的等待循环没有这个变量。
- 原 `check_security_group` 会创建全端口开放的安全组；脚本只创建放行 22 端口的安全组。
- 原 `main.py` 只把实例记在 `running.json`，没有独立的销毁命令；脚本写独立状态文件，并提供 `terminate` 子命令。
- 脚本不覆盖 `tcl-temp/instance.json`，不会误销毁现有实例。

## 注意

- 竞价实例可能被回收。被回收后状态文件里的 IP 和密码失效，重新执行 `create`。被回收的 IP 可能已分配给其他用户，`DescribeInstances` 查不到实例 ID 时不要再连该 IP。
- CAM 子账号没有 TAT 权限（`tat:DescribeAutomationAgentStatus` 返回 `UnauthorizedOperation`），不能通过云助手在实例内执行命令，排查只能走 SSH。
- 停止实例用 `StopInstances` 仍会保留部分计费资源；不再使用就执行 `terminate`。
- 安全组 22 端口来源为 `0.0.0.0/0`，实例用完即销毁。
- `tcl-temp/cred.json` 和 `tcl-temp/tcl-temp-instance.json` 含敏感信息，不要提交，不要写进文档。
