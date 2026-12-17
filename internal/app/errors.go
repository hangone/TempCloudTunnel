package app

import (
	"fmt"
	"strings"
)

type Error struct {
	Code     string
	Message  string
	Details  any
	Hint     string
	ExitCode int
	Cause    error
}

func (e *Error) Error() string {
	return e.Message
}

func (e *Error) Unwrap() error {
	return e.Cause
}

func (e *Error) ErrorCode() string {
	return e.Code
}

func fail(code, format string, args ...any) *Error {
	return failDetails(code, fmt.Sprintf(format, args...), nil)
}

func failDetails(code, message string, details any) *Error {
	err := failHint(code, message, hintForCode(code))
	err.Details = details
	return err
}

func failHint(code, message, hint string) *Error {
	return &Error{
		Code:     code,
		Message:  message,
		Hint:     hint,
		ExitCode: exitCodeForCode(code),
	}
}

func failCause(code string, cause error, format string, args ...any) *Error {
	err := fail(code, format, args...)
	err.Cause = cause
	return err
}

var argumentHints = map[string]string{
	"ARGUMENT_INVALID":               "运行 tct help COMMAND 查看参数。",
	"BANDWIDTH_INVALID":              "带宽取 1 到 200 Mbps，例如 --bandwidth 10。",
	"COMMAND_UNKNOWN":                "",
	"CONFIG_ACTION_REQUIRED":         "运行 tct config path、show、get、set 或 init。",
	"CONFIG_ACTION_UNKNOWN":          "可用操作：path、show、get、set、init。",
	"CONFIG_KEY_UNKNOWN":             "运行 tct config show 查看可用键，或 tct help config。",
	"CONFIG_VALUE_INVALID":           "检查取值格式，运行 tct config show 查看当前配置。",
	"DURATION_INVALID":               "使用 30s、5m、2h 这类时间写法。",
	"ENV_SHELL_UNSUPPORTED":          "可用 shell：sh、bash、zsh、fish、powershell、pwsh。",
	"GUIDE_TOPIC_UNKNOWN":            "可用教程：" + strings.Join(guideTopics(), "、") + "。",
	"IMAGE_ID_REQUIRES_REGION":       "同时提供 --region，例如 --region ap-guangzhou --image-id img-xxxx。",
	"INSTANCE_NAME_TOO_LONG":         "缩短 --name，实例名称最长 128 个字符。",
	"LISTEN_HOST_INVALID":            "SOCKS5 监听地址使用回环地址，例如 127.0.0.1 或 ::1。",
	"LISTEN_PORT_INVALID":            "选择 1 到 65535 之间的端口，例如 --listen-port 1080。",
	"LOG_LINES_INVALID":              "行数使用大于零的整数，例如 --lines 200。",
	"MAX_HOURLY_INVALID":             "价格上限使用大于等于零的有限数字，例如 --max-hourly 0.08；0 表示不限制。",
	"MCP_CLIENT_UNKNOWN":             "可用客户端：codex、claude、claude-desktop（claude_desktop）、claude-code、cursor、vscode（vs-code）。",
	"REMOTE_COMMAND_INVALID":         "",
	"REMOTE_COMMAND_REQUIRED":        "远程命令写在 -- 后面，例如 tct exec -- uname -a。",
	"SECURITY_GROUP_REQUIRES_REGION": "同时提供 --region，例如 --region ap-guangzhou --security-group-id sg-xxxx。",
	"SKILL_ACTION_UNKNOWN":           "可用 Skill 操作：show、path、install。",
	"SKILL_CLIENT_UNKNOWN":           "可用客户端：codex、claude、agents。",
	"SKILL_PATH_INVALID":             "检查 --dest 路径，文件名为 SKILL.md 或传入一个目录。",
	"SOURCE_IP_INVALID":              "SSH 来源使用 auto、IPv4 地址或 CIDR。",
	"SOURCE_IP_NOT_IPV4":             "SSH 来源使用 IPv4 地址或 CIDR，例如 203.0.113.10 或 203.0.113.0/24。",
	"SOURCE_IP_UNRESOLVED":           "用 --ssh-source 指定当前公网 IPv4 或 CIDR，或使用默认的 0.0.0.0/0。",
	"SSH_PORT_INVALID":               "SSH 端口使用 1 到 65535 之间的整数。",
	"SSH_PORT_REQUIRES_CUSTOM_IMAGE": "官方 Ubuntu 镜像使用 22 端口。需要自定义端口时提供 --image-id 和 --region。",
	"TTL_INVALID":                    "使用 30m、2h、8h 这类时间写法。",
	"ZONE_REQUIRES_REGION":           "同时提供 --region，例如 --region ap-guangzhou --zone ap-guangzhou-3。",
}

func exitCodeForCode(code string) int {
	if _, ok := argumentHints[code]; ok {
		return 2
	}
	return 1
}

var errorHints = map[string]string{
	"CREDENTIALS_MISSING":                 "运行 tct init 配置凭据，或设置 TENCENTCLOUD_SECRET_ID、TENCENTCLOUD_SECRET_KEY 和可选的 TENCENTCLOUD_SESSION_TOKEN。",
	"CREDENTIAL_VERIFY_FAILED":            "检查 SecretId、SecretKey 和子账号的 cvm:DescribeRegions 权限。",
	"CREDENTIAL_FILE_PERMISSIONS":         "运行 chmod 600 修正凭据文件权限。",
	"CLOUD_CLIENT_FAILED":                 "检查凭据是否为空，重新运行 tct init。",
	"REGION_UNAVAILABLE":                  "运行 tct regions 查看账号可访问地域。",
	"NO_SELLABLE_CANDIDATE":               "放宽 --max-hourly，或去掉 --region 和 --instance-type 后重试 tct plan。",
	"IMAGE_INCOMPATIBLE":                  "去掉 --image-id，让 tct 自动选择官方 Ubuntu 镜像。",
	"REGION_SCAN_INCOMPLETE":              "部分地域查询失败。稍后重试，或加 --region 缩小范围。",
	"STATE_BUSY":                          "等待其他 tct 命令结束。需要并行运行时用 --state-dir 指定独立目录。",
	"STATE_MISSING":                       "先运行 tct up 创建实例。",
	"STATE_PERMISSIONS_INSECURE":          "运行 chmod 600 修正状态文件权限。",
	"STATE_INVALID":                       "检查状态文件内容，必要时运行 tct down 后重新 tct up。",
	"RUNTIME_STATE_INVALID":               "检查代理状态文件，或运行 tct stop 后重新 tct restart。",
	"RUNTIME_STATE_PERMISSIONS":           "运行 chmod 600 修正代理状态文件权限。",
	"INSTANCE_READY_FAILED":               "查看 details.instance_preserved 判断实例是否保留；保留的实例用 tct status 查看状态，tct restart 重试启动代理，tct down 清理。",
	"CONFIG_ERROR":                        "运行 tct config show 查看配置，或删除配置文件后执行 tct config init。",
	"PROXY_START_FAILED":                  "运行 tct logs 查看代理日志。实例已保留，运行 tct restart 重试启动代理，或运行 tct down 清理。",
	"PROXY_CHECK_FAILED":                  "确认代理正在运行：tct status，然后运行 tct restart。",
	"INSTANCE_NO_PUBLIC_IP":               "实例没有公网 IP。运行 tct down 后重新 tct up。",
	"INSTANCE_NOT_READY":                  "实例仍在启动。等待后重试 tct up，或查看 tct status。",
	"INSTANCE_NOT_MANAGED":                "tct terminate 只终止带 ManagedBy=tct 标签的实例。先运行 tct list 核对实例 ID。",
	"INSTANCE_PROTECTED":                  "在腾讯云控制台关闭实例的销毁保护，或让保护过期后重试 tct down 或 tct terminate。",
	"INSTANCE_RESTRICTED":                 "实例处于受限状态，先查看腾讯云控制台中的实例限制说明，恢复后再运行 tct up。",
	"INSTANCE_OPERATION_FAILED":           "实例最近一次操作失败，先查看腾讯云控制台中的实例操作记录，再重试 tct up。",
	"INSTANCE_QUERY_FAILED":               "检查凭据权限和网络，然后运行 tct status。",
	"INSTANCE_QUERY_UNCONFIRMED":          "查询结果不明确时 tct 会保留本地状态。检查凭据和网络后重试 tct terminate 或 tct down。",
	"INSTANCE_CREATE_FAILED":              "查看 details.last_error。放宽价格或机型限制后重试。",
	"INSTANCE_CREATE_UNCERTAIN":           "创建结果待确认。运行 tct status 或 tct down，工具会按 RunID 核对。",
	"INSTANCE_TERMINATE_UNCONFIRMED":      "运行 tct status 和 tct down 继续核对，资源记录会保留。",
	"SECURITY_GROUP_DELETE_FAILED":        "实例终止后安全组仍被占用时重试 tct down。",
	"INTERACTIVE_TERMINAL_REQUIRED":       "交互命令需要终端。查看状态用 tct status 或 tct tui --json，执行远程命令用 tct exec。",
	"REMOTE_COMMAND_FAILED":               "远程命令返回非零退出码。读取 details.stdout 和 details.stderr。",
	"REMOTE_COMMAND_TIMEOUT":              "提高 --timeout，或把长任务放到 nohup 中执行。",
	"PROXY_NOT_RUNNING":                   "运行 tct up 或 tct restart 启动代理。",
	"CONFIRMATION_REQUIRED":               "破坏性操作需要显式确认。CLI 加 --yes，MCP 传 confirmed=true。",
	"CONFIG_FILE_PERMISSIONS":             "运行 chmod 600 修正配置文件的权限。",
	"CONFIG_FILE_NOT_REGULAR":             "配置文件必须是普通文件，删除目录或特殊文件后运行 tct config init。",
	"CONFIG_JSON_INVALID":                 "修正配置文件里的 JSON，或删除文件后运行 tct config init 重新生成。",
	"CONFIG_VERSION_UNSUPPORTED":          "删除配置文件后运行 tct config init 重新生成。",
	"CONFIG_FILE_READ_FAILED":             "检查配置文件是否可读，然后重试。",
	"CONFIG_FILE_STAT_FAILED":             "检查配置文件路径和权限，然后重试。",
	"CONFIG_DIRECTORY_CREATE_FAILED":      "检查配置目录路径和权限，然后重试。",
	"CONFIG_DIRECTORY_PERMISSIONS":        "运行 chmod 700 修正配置目录权限。",
	"CONFIG_DIRECTORY_PERMISSIONS_FAILED": "运行 chmod 700 修正配置目录权限。",
	"CONFIG_ENCODE_FAILED":                "检查配置取值，修正后重试。",
	"CONFIG_NIL":                          "检查配置调用参数，或运行 tct config init 重新生成。",
	"CONFIG_WRITE_FAILED":                 "检查配置目录是否可写、磁盘空间是否充足，然后重试。",
	"CONFIG_PATH_INVALID":                 "检查 --config 或 TCT_CONFIG 的路径写法。",
	"CONFIG_PATH_UNAVAILABLE":             "设置 HOME 环境变量后重试。",
	"COMPLETION_SHELL_UNSUPPORTED":        "可用 shell：bash、zsh、fish、powershell、pwsh。",
	"SKILL_FILE_EXISTS":                   "加 --force 覆盖已有 Skill 文件。",
	"SKILL_WRITE_FAILED":                  "检查目标目录是否可写、磁盘空间是否充足，然后重试。",
	"INIT_INPUT_FAILED":                   "改用 tct init --secret-id ID --secret-key KEY --non-interactive。",
	"CREDENTIAL_FILE_EXISTS":              "加 --force 覆盖已有凭据文件。",
	"INSTANCE_TERMINATE_FAILED":           "确认实例 ID 和地域，然后重试 tct terminate。",
	"CONFIRMATION_MISSING":                "破坏性操作需要显式确认。CLI 加 --yes，MCP 传 confirmed=true。",
	"REMOTE_COMMAND_MISSING":              "远程命令写在 -- 后面，例如 tct exec -- uname -a。",
	"LOG_READ_FAILED":                     "确认代理日志存在：tct logs。",
	"STATE_LOCK_FAILED":                   "确认状态目录可写，然后重试。",
	"STATE_LOCK_RELEASE_FAILED":           "检查状态目录权限，然后重试。",
	"STATE_DIR_CREATE_FAILED":             "检查状态目录路径和权限。",
	"STATE_DIR_PERMISSIONS_FAILED":        "运行 chmod 700 修正状态目录权限。",
	"CREDENTIAL_FILE_NOT_REGULAR":         "把凭据文件换成一个普通 JSON 文件，并设置权限 0600。",
	"CREDENTIAL_FILE_UNREADABLE":          "检查凭据文件路径和读取权限。",
	"CREDENTIAL_FILE_INVALID":             "凭据文件需要是包含 SecretId 和 SecretKey 的 JSON 对象。",
	"CREDENTIAL_FIELDS_MISSING":           "在凭据文件中填写 SecretId 和 SecretKey。",
	"CREDENTIAL_DIR_CREATE_FAILED":        "检查凭据目录路径和写入权限。",
	"CREDENTIAL_DIR_PERMISSIONS":          "运行 chmod 700 修正凭据目录权限。",
	"CREDENTIAL_DIR_PERMISSIONS_FAILED":   "运行 chmod 700 修正凭据目录权限。",
	"CREDENTIAL_PATH_INVALID":             "检查 --credentials 或 TCT_CRED 的路径写法。",
	"HOME_UNAVAILABLE":                    "设置 HOME 环境变量，或显式传入路径选项。",
	"INSTANCE_CLEANUP_FAILED":             "运行 tct list 核对实例，确认后用 tct terminate 清理。",
	"INSTANCE_LIST_FAILED":                "检查凭据权限和网络，然后重试 tct list。",
	"INSTANCE_PASSWORD_MISSING":           "运行 tct down 后重新执行 tct up。",
	"INTERNAL_ERROR":                      "记录完整输出并上报问题。",
	"LOG_TOO_LARGE":                       "清理或轮转 proxy.log 后重试，例如 mv proxy.log proxy.log.1。",
	"PENDING_RUN_REMOVE_FAILED":           "手动删除状态目录中的 pending-run-*.json，再运行 tct down。",
	"PENDING_RUN_QUERY_FAILED":            "检查凭据权限和网络，重新运行 tct status 或 tct down 核对实例。",
	"PENDING_RUNS_AMBIGUOUS":              "运行 tct list 核对 RunID 标签和实例 ID，确认后运行 tct down 或 tct terminate 清理。",
	"PENDING_STATE_INCOMPLETE":            "运行 tct down 清理待确认记录，再重新执行 tct up。",
	"PENDING_STATE_INVALID":               "检查 pending-run-*.json 内容，必要时手动删除后执行 tct down。",
	"PENDING_STATE_PERMISSIONS":           "运行 chmod 600 修正 pending-run-*.json 权限。",
	"PENDING_STATE_UNREADABLE":            "检查 pending-run-*.json 的读取权限。",
	"PROXY_LOG_OPEN_FAILED":               "检查状态目录权限和磁盘空间。",
	"PROXY_SECRET_CREATE_FAILED":          "检查状态目录权限和磁盘空间，然后重试 tct up。",
	"PROXY_SECRET_PERMISSIONS_FAILED":     "运行 chmod 700 修正状态目录权限。",
	"PROXY_SECRET_WRITE_FAILED":           "检查状态目录可写和磁盘空间。",
	"PROXY_STOP_FAILED":                   "重试 tct stop，或运行 tct down 继续清理。",
	"PROXY_STOP_UNVERIFIED":               "运行 tct stop 清理代理状态，再运行 tct restart 或 tct down。",
	"PROXY_STOP_TIMEOUT":                  "等待进程退出后重试，或用 kill 结束剩余代理进程。",
	"PROXY_FAILED":                        "读取 tct logs 检查 SSH 隧道和监听端口错误，然后运行 tct restart。",
	"RANDOM_FAILED":                       "重试命令，系统随机源不可用时检查运行环境。",
	"REGION_SCAN_FAILED":                  "重试，或加 --region 缩小扫描范围。",
	"SECURITY_GROUP_RECORD_REMOVE_FAILED": "检查状态目录权限，手动删除对应 security-group-*.json。",
	"SECURITY_GROUP_STATE_INVALID":        "检查 security-group-*.json 内容，必要时删除后重试 tct down。",
	"SSH_PTY_FAILED":                      "远端 sshd 不可用时重新创建实例。",
	"SSH_SESSION_FAILED":                  "重试 tct shell；持续失败时执行 tct down 后重建。",
	"SSH_SHELL_FAILED":                    "重试 tct shell，检查远端 sshd 和用户 shell。",
	"STATE_DIR_INVALID":                   "换一个可写目录，或删除同名文件。",
	"STATE_ENCODE_FAILED":                 "检查状态文件内容，必要时运行 tct down 后重建。",
	"STATE_INCOMPLETE":                    "运行 tct down 后重新 tct up。",
	"STATE_PERMISSIONS_FAILED":            "运行 chmod 600 修正状态文件权限。",
	"STATE_REMOVE_FAILED":                 "检查状态目录权限，手动删除 state.json 后重试。",
	"STATE_RENAME_FAILED":                 "检查状态目录权限和磁盘空间。",
	"STATE_SYNC_FAILED":                   "检查磁盘状态和状态目录权限。",
	"STATE_UNREADABLE":                    "检查状态文件读取权限。",
	"STATE_WRITE_FAILED":                  "检查状态目录权限和磁盘空间。",
	"TERMINAL_RAW_FAILED":                 "在支持 raw mode 的终端中运行 tct shell。",
	"TERMINAL_SIZE_FAILED":                "重试 tct shell，或手动调整终端尺寸。",
	"SECURITY_GROUP_CREATE_FAILED":        "检查 VPC 权限和地域配额，然后重试。",
	"SECURITY_GROUP_RECORD_FAILED":        "检查状态目录权限，然后重试 tct down。",
	"PROXY_PID_UNVERIFIED":                "运行 tct stop 清理代理状态，再运行 tct restart。",
	"SSH_CONNECT_FAILED":                  "实例已保留。检查安全组 SSH 来源和实例状态，运行 tct restart 重试启动代理，或运行 tct down 清理。",
	"SSH_EXEC_FAILED":                     "读取 details.stderr，确认远端命令和网络。",
	"REGIONS_QUERY_FAILED":                "检查凭据权限和网络，然后运行 tct regions。",
}

func hintForCode(code string) string {
	if hint, ok := argumentHints[code]; ok {
		return hint
	}
	return errorHints[code]
}
