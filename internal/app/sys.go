package app

import (
	"errors"
	"os"
	"os/exec"
	"runtime"
)

var errStateLocked = errors.New("状态目录正在被另一个 TCT 命令使用")

func runCommand(name string, args ...string) (string, error) {
	command := exec.Command(name, args...)
	configureExternalCommand(command)
	output, err := command.Output()
	return string(output), err
}

// privateFilePermissions 判断文件是否只允许当前用户访问。
// Windows 使用 ACL 管理访问权限，常规文件的 Mode().Perm() 固定包含组和其他位。
func privateFilePermissions(mode os.FileMode) bool {
	return runtime.GOOS == "windows" || mode.Perm()&0o077 == 0
}
