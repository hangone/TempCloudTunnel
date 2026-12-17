# 使用场景手册

适用读者：已经把 `tct` 跑通，需要把它接进日常工具链的用户。

完成目标：按场景复制命令，让 curl、git、浏览器、包管理器、Docker、远程开发和 CI 走临时代理，同时在不用时销毁资源。

以下命令假设代理已在运行，地址为 `socks5h://127.0.0.1:1080`。换过端口时替换数字。

第一次使用先运行 `tct quickstart` 看完整步骤，配好凭据后运行 `tct quickstart --yes` 一次完成检查、创建和出口验证。下面按场景列出日常用法。

日常查看状态用 `tct tui`，一屏看到实例、代理、SOCKS URL、到期时间和快捷动作。面板内按 `n` 创建，`r` 刷新，`c` 检查出口，`s` 打开 shell，`l` 查看日志，`d` 销毁，`q` 退出。不想进面板时用 `tct status` 和 `tct list`，终端默认输出中文表格。把输出接进脚本时加 `--json`，拿到单个 JSON 文档。

```bash
tct tui             # 交互面板，需要终端
tct status          # 一次性查看状态
tct status --json   # 脚本读取
tct --output text status   # 临时覆盖配置文件里的输出格式
```

输出格式优先级从高到低是 `--text`/`--json`、`--output auto|text|json`、配置文件 `output`、内置 `auto`。`auto` 在终端显示表格，在管道或文件输出 JSON。

## 1. curl

单次请求：

```bash
curl --socks5-hostname 127.0.0.1:1080 https://api.ipify.org
```

`tct` 的监听端只实现 SOCKS5。`tct env` 生成 8 个变量，其中 6 个代理变量的值都是 `socks5h://`，curl 按 SOCKS5 握手，可以直接用：

```bash
eval "$(tct env --shell sh)"
curl https://ipinfo.io/json
```

把变量改成 `http://127.0.0.1:1080` 之后，curl 会发 HTTP `CONNECT`，代理直接断开，退出码 56。看到 56 时检查变量前缀是不是 `socks5h://`。

只看响应头：

```bash
curl -I --socks5-hostname 127.0.0.1:1080 https://example.com
```

下载文件：

```bash
curl -L --socks5-hostname 127.0.0.1:1080 -o archive.tar.gz https://example.com/archive.tar.gz
```

## 2. git

临时给单个仓库设置代理：

```bash
git config --local http.proxy socks5h://127.0.0.1:1080
git clone https://github.com/hangone/TempCloudTunnel.git
```

用完删除：

```bash
git config --local --unset http.proxy
```

只对一次命令生效：

```bash
git -c http.proxy=socks5h://127.0.0.1:1080 clone https://github.com/hangone/TempCloudTunnel.git
```

git 也读 `ALL_PROXY`。`tct env` 的默认值可以直接用：

```bash
eval "$(tct env --shell sh)"
git clone https://github.com/hangone/TempCloudTunnel.git
```

只有把 `HTTPS_PROXY` 改成 `http://127.0.0.1:1080` 时，git 才会发 HTTP `CONNECT` 并失败。保持 `socks5h://` 即可。

SSH 方式走代理，在 `~/.ssh/config` 里加：

```text
Host github.com
  ProxyCommand nc -X 5 -x 127.0.0.1:1080 %h %p
```

## 3. 浏览器

Chrome 启动独立配置，代理只影响这个窗口：

```bash
open -na "Google Chrome" --args --user-data-dir=/tmp/tct-chrome --proxy-server="socks5://127.0.0.1:1080"
```

Chrome 的 `--proxy-server` 参数只认 `socks5://`，这个值不是环境变量。`tct env` 输出的 `ALL_PROXY`、`HTTP_PROXY`、`HTTPS_PROXY` 仍然是 `socks5h://`，两处写法不同。

Firefox 在「设置」的「网络设置」里选择手动代理，SOCKS 主机填 `127.0.0.1`，端口填 `1080`，勾选「使用 SOCKS v5 时代理 DNS 查询」。

访问 `https://ipinfo.io/json` 确认出口 IP。

## 4. pip 与 npm

pip 和 npm 都支持 SOCKS5，直接用 `socks5h://127.0.0.1:1080`。`tct env` 输出的默认值就是这种写法，可以直接 `eval`。

pip 需要 PySocks 才能处理 SOCKS 代理。先装依赖，再装包：

```bash
pip install PySocks
pip install --proxy socks5h://127.0.0.1:1080 requests
```

不装 `PySocks` 时 pip 报 `Missing dependencies for SOCKS support`。

pip 也读 `ALL_PROXY`、`HTTP_PROXY`、`HTTPS_PROXY`，装了 PySocks 之后这三个变量都能用：

```bash
eval "$(tct env --shell sh)"
pip install requests
```

npm：

```bash
npm config set proxy socks5h://127.0.0.1:1080
npm config set https-proxy socks5h://127.0.0.1:1080
npm install
npm config delete proxy
npm config delete https-proxy
```

只对一次安装生效：

```bash
npm --proxy socks5h://127.0.0.1:1080 --https-proxy socks5h://127.0.0.1:1080 install
```

npm 的 `--proxy` 传 `http://127.0.0.1:1080` 时发 HTTP `CONNECT`，`tct` 的监听端会直接断开，安装失败。`socks5h://` 是可用写法。

npm 也读 `HTTP_PROXY` 和 `HTTPS_PROXY`，`tct env` 的 `socks5h://` 值可以直接用：

```bash
eval "$(tct env --shell sh)"
npm install
```

## 5. Docker

Docker CLI 是 Go 程序，读 `HTTP_PROXY` 和 `HTTPS_PROXY`，支持 `socks5h://`。给当前 shell 注入代理后，CLI 发起的请求走代理：

```bash
eval "$(tct env --shell sh)"
docker pull ubuntu:24.04
```

镜像实际由守护进程拉取。Docker Desktop 的代理设置和 Linux 上的 `dockerd` 配置都只接受 `http://` 或 `https://` 代理地址，填 `socks5h://` 不会生效。`tct` 只提供 SOCKS5，所以守护进程拉镜像需要在本机加一层 SOCKS 到 HTTP CONNECT 的转换，把转换层的地址填进 Docker 代理设置。

构建阶段在容器内下载依赖，用构建参数传入代理，地址指向宿主机。`tct` 默认只监听 `127.0.0.1`，先在宿主机把 SOCKS5 端口转发到容器可访问的局域网地址。把 `192.168.1.10` 替换为宿主机局域网 IPv4，macOS 可以用 `ipconfig getifaddr en0` 查询：

```bash
socat TCP-LISTEN:18080,bind=192.168.1.10,fork TCP:127.0.0.1:1080
```

`socat` 转发层无认证，绑定具体局域网地址后，用防火墙限制只允许需要的容器网段或主机访问 18080 端口。再把构建参数设为 `socks5h://host.docker.internal:18080`：

```bash
docker build \
  --build-arg ALL_PROXY=socks5h://host.docker.internal:18080 \
  -t demo .
```

`Dockerfile` 里需要声明并导出这个参数：

```dockerfile
ARG ALL_PROXY
ENV ALL_PROXY=$ALL_PROXY
```

在容器里访问代理，使用宿主地址：

```bash
docker run --rm -e ALL_PROXY=socks5h://host.docker.internal:18080 curlimages/curl https://api.ipify.org
```

`host.docker.internal` 在 Docker Desktop 上可用。Linux 上改用 `--add-host=host.docker.internal:host-gateway`，同时确认 18080 端口允许容器网段访问，并把代理地址中的 `host.docker.internal` 替换为容器可达的宿主机局域网 IPv4。`tct` 默认只监听回环地址，需要在宿主机另做转发。

## 6. 远程开发

VS Code 远程 SSH 走代理，在 `~/.ssh/config` 里为目标主机加：

```text
Host tct-dev
  HostName 203.0.113.10
  User ubuntu
  ProxyCommand nc -X 5 -x 127.0.0.1:1080 %h %p
```

然后用 `tct exec` 在实例上装开发环境：

```bash
tct exec -- sudo apt-get update
tct exec -- sudo apt-get install -y build-essential
```

长期开发时把 `--ttl` 设长一些，并在结束前确认销毁：

```bash
tct up --ttl 8h --name dev
tct shell
tct down
```

## 7. scp 传文件

先读实例的 IP 和 SSH 端口。文本模式的 `tct status` 显示公网 IP，SSH 端口默认 22。需要脚本同时读取 IP 和端口时使用 JSON：

```bash
tct status --json | jq -r '.data.instance.ip, .data.instance.ssh_port'
```

密码保存在状态文件 `state.json` 的 `password` 字段，权限 `0600`。用 `sshpass` 从文件读取密码，不打印整个文件：

```bash
export SSHPASS="$(jq -r .password ~/.local/state/tct/state.json)"
```

上传：

```bash
sshpass -e scp -P 22 ./file.tar.gz ubuntu@203.0.113.10:/tmp/
```

下载：

```bash
sshpass -e scp -P 22 ubuntu@203.0.113.10:/tmp/result.log ./
```

做完清掉变量：

```bash
unset SSHPASS
```

实例主机键记录在状态目录的 `known_hosts`，用 `-o UserKnownHostsFile` 指定，避免主机键校验失败：

```bash
sshpass -e scp -o UserKnownHostsFile=~/.local/state/tct/known_hosts ./file ubuntu@203.0.113.10:/tmp/
```

`203.0.113.10` 和 `22` 换成 `tct status --json` 返回的 `data.instance.ip` 和 `data.instance.ssh_port`。换过 `--state-dir` 时，把 `~/.local/state/tct` 换成实际目录。

## 8. 多终端复用

同一台机器上的多个终端共用同一个代理进程，不需要重复 `up`。

终端 A：

```bash
tct up --ttl 2h
tct tui
```

终端 B：

```bash
export ALL_PROXY=socks5h://127.0.0.1:1080
curl https://api.ipify.org
```

终端 C：

```bash
tct status
tct logs --follow
```

`up` 会复用状态文件里的运行实例。终端 A 用 `tct tui` 观察全局状态，需要进远端时在面板里选择 shell 动作，其他终端继续执行 `status`、`logs` 和 `exec`。`down` 在任何终端执行都会停止全局代理。

## 9. 定时清理

用 `--ttl` 让 `tct` 自己清理：

```bash
tct up --ttl 90m
```

到期后本地 watchdog 自动执行 `down`。watchdog 是本机进程，机器休眠或关机后不会触发。

每小时清理一次本地记录的到期实例：

```bash
tct reap --dry-run
tct reap
```

写进 crontab。cron 的输出接到文件，默认格式是 JSON，加 `--text` 让日志保持中文文本：

```cron
0 * * * * /usr/local/bin/tct reap --text >> ~/tct-reap.log 2>&1
```

`tct reap` 只读状态目录里的 `state.json`。它检查这一个实例的 `expires_at`，到期就执行 `down`，没有到期时间就跳过。它不扫描云端其他实例。云端存在但本地没有记录的实例用 `tct list` 找出来，再执行 `tct terminate`。

注意 cron 的环境里没有交互式 shell 的变量，凭据需要写在 `$XDG_CONFIG_HOME/tct/credentials.json`（未设置 `XDG_CONFIG_HOME` 时为 `~/.config/tct/credentials.json`）。

## 10. CI 中使用

在 CI 里通过环境变量注入凭据：

```yaml
steps:
  - run: |
      tct up --ttl 30m --bandwidth 10 --state-dir "$RUNNER_TEMP/tct" --text
      curl --socks5-hostname 127.0.0.1:1080 https://api.ipify.org
      tct exec --state-dir "$RUNNER_TEMP/tct" --text -- uname -a
      tct down --state-dir "$RUNNER_TEMP/tct" --text
```

把密钥放在 CI 的加密变量里，命名为 `TENCENTCLOUD_SECRET_ID` 和 `TENCENTCLOUD_SECRET_KEY`。

`down` 放在 `always()` 或 `if: always()` 步骤里，保证失败时也释放资源：

```yaml
  - if: always()
    run: tct down --state-dir "$RUNNER_TEMP/tct" --text
```

每次 job 用独立的 `--state-dir`，避免并行任务抢锁：

```bash
tct up --ttl 30m --state-dir "$RUNNER_TEMP/tct"
```

`up`、`exec`、`down` 使用同一个 `--state-dir`。`up` 把实例写进这个目录，`down` 从同一个目录读取记录并终止实例。两处目录不同时，`down` 找不到实例，云资源会留在账号里。

## 11. 与其他方案的成本对比

`tct` 使用腾讯云抢占式 CVM，按秒计费，创建和销毁都在一条命令内完成。

| 方案 | 计费单位 | 启动时间 | 出口位置 | 适合场景 |
| --- | --- | --- | --- | --- |
| `tct` | 秒 | 约 1 到 3 分钟 | 可选地域 | 短时任务、需要 shell |
| 常驻云主机 | 月 | 分钟级 | 固定 | 长期服务 |
| 商业代理 | 流量或月 | 秒级 | 供应商决定 | 只要 HTTP 出口 |
| 本机 VPN | 月 | 秒级 | 固定 | 长期固定出口 |

控制成本的做法：

- 短任务用 `--ttl 30m`。
- 高流量任务先估算流量费用，再决定带宽。
- 不用时立即 `down`。
- 本地有状态记录时用 `tct reap --dry-run` 检查到期时间，再用 `tct reap` 清理。
- 用 `plan` 比较地域价格，抢低价区。

## 12. 组合示例

抓取网页并保存：

```bash
eval "$(tct env --shell sh)"
curl -L https://example.com -o page.html
```

在实例上跑构建，把产物拉回本机：

```bash
tct up --ttl 1h --name build
tct exec -- bash -lc 'cd /tmp && git clone https://github.com/hangone/TempCloudTunnel.git'
tct exec -- bash -lc 'cd /tmp/TempCloudTunnel && go build -o tct ./cmd/tct'
sshpass -e scp -o UserKnownHostsFile=~/.local/state/tct/known_hosts ubuntu@203.0.113.10:/tmp/TempCloudTunnel/tct ./tct-linux
tct down
```

`sshpass -e` 从 `SSHPASS` 环境变量读密码，取值方法见第 7 节。

需要完整参数说明时运行：

```bash
tct quickstart
tct guide quickstart
tct commands
tct help up
```
