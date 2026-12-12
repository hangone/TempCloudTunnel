# TempCloudTunnel

[![CI](https://github.com/hangone/TempCloudTunnel/actions/workflows/ci.yml/badge.svg)](https://github.com/hangone/TempCloudTunnel/actions/workflows/ci.yml)
[![Release](https://img.shields.io/github/v/release/hangone/TempCloudTunnel)](https://github.com/hangone/TempCloudTunnel/releases)
[![License](https://img.shields.io/github/license/hangone/TempCloudTunnel)](LICENSE)

`tct` 是一个单二进制的腾讯云抢占式 CVM 工具。它自动选择低价的 `SPOTPAID` 实例，建立 SSH 隧道，在本机提供 SOCKS5 代理，并支持交互式 shell、一次性远程命令和结构化 JSON 输出。

适合临时出口、远程排障和由脚本或 AI agent 管理的短生命周期云主机。实例默认命名为 `TempCloudTunnel`，可以随时查看、复用和销毁。

## 功能

- 扫描腾讯云地域，筛选可售的抢占式 CVM，按小时价、库存和地域排序。
- 创建 Ubuntu 实例、安全组和 SSH 隧道，在本机启动 `socks5h://127.0.0.1:1080`。
- 提供 `plan`、`up`、`status`、`down`、`doctor` 和 `logs` 管理命令。
- 通过 `tct shell` 进入交互式远端 shell，支持 PTY 和终端窗口尺寸同步。
- 通过 `tct exec` 执行一次性远端命令，保留远端退出码，区分 stdout 和 stderr。
- 管理命令默认输出 JSON，带稳定错误码和退出码，适合 CLI agent 调用。
- 记录实例状态、临时安全组和不确定的创建请求，后续命令可以核对并清理。
- 使用 Go 编译成单个二进制，支持 macOS 和 Linux，部署时只需这一个文件。

## 安装

需要 Go 1.26 或更高版本：

```bash
git clone https://github.com/hangone/TempCloudTunnel.git
cd TempCloudTunnel
go build -o tct ./cmd/tct
./tct --version
```

也可以安装到 Go 的用户二进制目录：

```bash
go install github.com/hangone/TempCloudTunnel/cmd/tct@latest
```

预编译版本发布在 [GitHub Releases](https://github.com/hangone/TempCloudTunnel/releases)。下载对应平台的文件后执行：

```bash
chmod +x tct_<OS>_<ARCH>
mv tct_<OS>_<ARCH> tct
./tct --help
```

## 配置凭据

在腾讯云 CAM 中创建密钥，并授予 CVM 和安全组相关权限。CLI 按以下顺序读取凭据：

1. 环境变量 `TENCENTCLOUD_SECRET_ID` 和 `TENCENTCLOUD_SECRET_KEY`
2. `--credentials PATH` 指定的 JSON 文件
3. `TCT_CRED` 指定的 JSON 文件
4. `~/.config/tct/credentials.json`
5. 当前目录的 `.tct/credentials.json`

JSON 文件格式：

```json
{
  "SecretId": "AKID...",
  "SecretKey": "..."
}
```

文件权限建议设为 `0600`：

```bash
chmod 600 ~/.config/tct/credentials.json
tct doctor
```

建议使用只具备 CVM 和 VPC 权限的子账号密钥。工具需要的 API 权限包括：

- CVM：`DescribeRegions`、`DescribeZoneInstanceConfigInfos`、`DescribeImages`、`RunInstances`、`DescribeInstances`、`TerminateInstances`
- VPC：`CreateSecurityGroupWithPolicies`、`DeleteSecurityGroup`

## 快速开始

查看候选机型和价格：

```bash
tct plan
```

创建实例并启动本地代理：

```bash
tct up
```

默认代理地址为 `socks5h://127.0.0.1:1080`。验证出口 IP：

```bash
curl --socks5-hostname 127.0.0.1:1080 https://api.ipify.org
```

打开远端 shell：

```bash
tct shell
```

执行远程命令：

```bash
tct exec -- uname -a
tct exec --text -- systemctl --failed
```

查看状态：

```bash
tct status
```

停止代理、终止实例并清理安全组：

```bash
tct down
```

## 命令

| 命令 | 用途 |
| --- | --- |
| `tct plan` | 查询可用地域和抢占式机型，按价格排序，不创建资源 |
| `tct up` | 复用可用实例或创建新实例，并启动 SOCKS5 代理 |
| `tct status` | 同时检查本地代理、状态文件和腾讯云实例 |
| `tct shell` | 复用或创建实例，打开带 PTY 的交互式 SSH shell |
| `tct exec -- COMMAND` | 在实例上执行一次性命令 |
| `tct logs` | 读取或跟随代理日志 |
| `tct doctor` | 检查凭据、状态目录、代理状态和监听端口 |
| `tct down` | 停止代理、终止实例并删除本次创建的安全组 |

### `plan` 和 `up`

| 参数 | 默认值 | 作用 |
| --- | --- | --- |
| `--region REGION` | 扫描全部地域 | 只查询一个地域 |
| `--zone ZONE` | 自动选择 | 指定可用区，需要 `--region` |
| `--instance-type TYPE` | 自动选择 | 指定 CVM 机型 |
| `--image-id ID` | 自动选择 Ubuntu | 指定镜像，需要 `--region` |
| `--max-hourly PRICE` | 不限 | 设置抢占式实例每小时最高价 |

`up` 还支持创建参数：

| 参数 | 默认值 | 作用 |
| --- | --- | --- |
| `--name NAME` | `TempCloudTunnel` | 追加到固定前缀后的实例标识 |
| `--ssh-source SOURCE` | `auto` | 安全组 SSH 来源 IPv4 或 CIDR |
| `--security-group-id ID` | 自动创建 | 复用安全组，需要 `--region` |
| `--listen-host HOST` | `127.0.0.1` | SOCKS5 监听地址 |
| `--listen-port PORT` | `1080` | SOCKS5 监听端口 |
| `--ssh-user USER` | `ubuntu` | SSH 用户名 |
| `--ssh-port PORT` | `22` | SSH 端口 |
| `--ssh-bind-address IP` | 系统路由 | SSH 连接使用的本机 IPv4 |
| `--accept-new-host-key` | 开启 | 首次连接时记录 SSH 主机键 |

实例名称始终以 `TempCloudTunnel` 开头：

```bash
tct up --name dev
# 腾讯云实例名称：TempCloudTunnel-dev

tct up --name TempCloudTunnel-test
# 腾讯云实例名称：TempCloudTunnel-test
```

### `shell` 和 `exec`

`shell` 和 `exec` 复用状态文件中状态为 `RUNNING` 的实例，没有可用实例时自动创建。远端命令放在 `--` 后面：

```bash
tct exec -- ls -h
tct exec --text -- systemctl --failed
```

`exec` 默认返回 JSON：

```json
{
  "ok": true,
  "command": "exec",
  "data": {
    "exit_code": 0,
    "stdout": "Linux ...\n",
    "stderr": "",
    "instance_id": "ins-...",
    "ssh_host": "203.0.113.10",
    "ssh_user": "ubuntu",
    "command": "'uname' '-a'",
    "duration_seconds": 1
  },
  "generated_at": "2026-12-13T00:00:00Z"
}
```

`--text` 只输出远端 stdout 和 stderr。远端命令返回非零退出码时，`tct exec` 使用同一退出码结束。连接 SSH 后不再持有状态目录锁，因此交互式 shell 保持打开时可以执行 `tct status` 或 `tct down`。

### 公共参数

| 参数 | 作用 |
| --- | --- |
| `--state-dir PATH` | 运行状态目录，也可以用 `TCT_STATE_DIR` 设置 |
| `--credentials PATH` | 指定腾讯云凭据 JSON 文件 |
| `--text` | 输出简洁文本 |
| `--version` | 显示版本 |
| `--help` | 显示帮助 |

## AI 与脚本调用

除 `shell` 和明确使用 `--text` 的情况外，命令默认输出单个 JSON 文档。成功响应的结构是：

```json
{
  "ok": true,
  "command": "up",
  "data": {},
  "generated_at": "2026-12-13T00:00:00Z"
}
```

失败响应的结构是：

```json
{
  "ok": false,
  "command": "plan",
  "error": {
    "code": "NO_SELLABLE_CANDIDATE",
    "message": "没有符合条件的可售抢占式实例。",
    "details": {}
  },
  "generated_at": "2026-12-13T00:00:00Z"
}
```

调用方读取 `ok`、`error.code` 和进程退出码：

- `0`：成功
- `1`：业务或运行环境错误
- `2`：命令或参数错误

推荐的 agent 工作流是 `tct plan`、`tct up`、`tct status`、`tct exec`、`tct down`。所有资源都记录在状态目录中，JSON 输出包含实例 ID、地域、代理地址和错误详情。

## 实例生命周期

状态目录默认位于 `~/.local/state/tct`，权限为 `0700`。主要文件如下：

| 文件 | 用途 |
| --- | --- |
| `state.json` | 当前实例、地区、密码和代理参数，权限 `0600` |
| `known_hosts` | 首次连接记录的 SSH 主机键 |
| `proxy-status.json` | 本地代理进程和监听状态 |
| `proxy.log` | 代理日志，达到 4 MiB 后轮转 |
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
- 抢占式实例按秒计费，公网流量另计，默认公网出口带宽为 10 Mbps。
- 抢占式实例可能被腾讯云回收。SSH 隧道断开后代理关闭，`status` 会显示具体状态。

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
./tct up --help
./tct exec --help
```

真实腾讯云流程需要在配置凭据的机器上验证：

```bash
tct plan
tct up
tct status
curl --socks5-hostname 127.0.0.1:1080 https://api.ipify.org
tct exec --text -- uname -a
tct shell
tct down
```

## 项目结构

```text
cmd/tct/            CLI 入口
internal/app/       命令、状态、远端 shell 与 exec
internal/cloud/     腾讯云 CVM/VPC API 与机型筛选
internal/proxy/     SSH 与 SOCKS5 实现
docs/               原 TCL 实现迁移参考
```

## 参与贡献

提交改动前先阅读 [CONTRIBUTING.md](CONTRIBUTING.md)。安全问题请按 [SECURITY.md](SECURITY.md) 的方式报告。项目使用 [MIT License](LICENSE)。

## 致谢

TempCloudTunnel 借鉴了 [ProbiusOfficial/TCL](https://github.com/ProbiusOfficial/TCL) 的腾讯云抢占式实例方案。TCL 提供了地域扫描、低价实例选择和安全组创建的早期实现，本项目在此基础上重写为 Go 单二进制 CLI，并增加 SOCKS5、交互式 shell、远程命令执行、结构化输出和资源恢复能力。
