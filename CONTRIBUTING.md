# 参与贡献

感谢你参与 TempCloudTunnel。

## 提交问题

提交 Issue 时请提供：

- `tct --version` 的输出
- 操作系统和 CPU 架构
- 完整命令和错误码
- 可以公开的 JSON 响应
- 复现步骤

密钥、实例密码、SSH 私钥、`state.json` 和代理日志中的敏感内容请先删除。

## 开发环境

需要 Go 1.26 或更高版本：

```bash
git clone https://github.com/hangone/TempCloudTunnel.git
cd TempCloudTunnel
go test ./...
go build -o tct ./cmd/tct
```

## 代码约定

- 使用 `gofmt` 格式化 Go 代码。
- 保留现有 JSON 字段、错误码和进程退出码的兼容性。
- 新命令保持 `output=auto` 默认值：终端输出文本，管道输出 JSON，同时支持 `--text` 和 `--json` 显式覆盖。
- 涉及云资源的改动要覆盖幂等、重试、不确定响应和清理失败。
- 测试使用假客户端，不依赖真实腾讯云凭据。
- 中文文档和注释使用直接、具体的表述。

提交前运行：

```bash
gofmt -w cmd internal
go test ./...
go test -race ./...
go vet ./...
go build -o tct ./cmd/tct
```

## Pull Request

Pull Request 请说明改动目的、用户可见行为和验证方式。涉及界面、命令参数或输出格式时，请同步更新 README。
