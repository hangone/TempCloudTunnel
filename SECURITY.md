# 安全政策

## 报告漏洞

请通过 GitHub 的私密漏洞报告功能提交安全问题：

https://github.com/hangone/TempCloudTunnel/security/advisories/new

报告中请包含受影响版本、复现步骤、影响范围和修复建议。不要在公开 Issue 中发布腾讯云密钥、实例密码、SSH 私钥或可利用细节。

## 凭据处理

TempCloudTunnel 读取腾讯云 API 密钥和实例 SSH 密码。凭据文件权限应为 `0600`，状态目录权限为 `0700`。提交代码、Issue、日志或截图前，请删除下列内容：

- `TENCENTCLOUD_SECRET_ID` 和 `TENCENTCLOUD_SECRET_KEY`
- `~/.config/tct/credentials.json`
- `.tct/credentials.json`
- `~/.local/state/tct/state.json`
- `~/.local/state/tct/pending-run-*.json`
- `~/.local/state/tct/security-group-*.json`
- `~/.local/state/tct/proxy-status.json`
- `~/.local/state/tct/watchdog.pid`
- `~/.local/state/tct/known_hosts`
- `~/.local/state/tct/*.log`
- `~/.local/state/tct/*.log.1`

发现密钥泄露时，请立即在腾讯云 CAM 轮换密钥，并检查 CVM、VPC 和安全组的操作记录。
