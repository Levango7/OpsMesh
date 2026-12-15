// Package taskvalidate 提供控制面 HTTP 与内嵌 gRPC TaskService 共用的命令校验。
package taskvalidate

import (
	"errors"
	"fmt"
	"strings"
)

// MaxCommandLen 单条任务命令的最大字节数（与既有控制面 4096 上限一致）。
const MaxCommandLen = 4096

// ValidateCommand 校验 shell 命令，拒绝换行、命令分隔、替换、变量展开、重定向、管道和后台执行。
// 规则与原 controlplane/server_tasks.go 的 validateCommand 一致，防止内联命令注入。
// 安全加固（2026-12）：原实现放行 `>`/`<`/`>&`/`&>` 重定向与 `${` 变量展开，可被
// 用来写任意文件（如 agent 以 root 运行时覆盖 authorized_keys / cron）或借 ${IFS}
// 绕过空白与分隔符限制，故一并拦截。合法运维需要重定向时请改用脚本通道。
func ValidateCommand(command string) error {
	if command == "" {
		return errors.New("command is empty")
	}
	if len(command) > MaxCommandLen {
		return fmt.Errorf("command too long (max %d bytes, got %d)", MaxCommandLen, len(command))
	}
	if strings.Contains(command, "\n") {
		return errors.New("command contains newline metacharacter ('\\n'): rejected")
	}
	if strings.Contains(command, "\r") {
		return errors.New("command contains carriage return metacharacter ('\\r'): rejected")
	}
	if strings.Contains(command, ";") {
		return errors.New("command contains command separator metacharacter (';'): rejected")
	}
	if strings.Contains(command, "$(") {
		return errors.New("command contains command substitution metacharacter ('$()'): rejected")
	}
	if strings.Contains(command, "${") {
		return errors.New("command contains parameter expansion metacharacter ('${}'): rejected")
	}
	if strings.Contains(command, "`") {
		return errors.New("command contains backtick metacharacter: rejected")
	}
	if strings.Contains(command, "|") {
		return errors.New("command contains pipe metacharacter ('|'): rejected")
	}
	if strings.Contains(command, ">") {
		return errors.New("command contains output redirection metacharacter ('>'): rejected")
	}
	if strings.Contains(command, "<") {
		return errors.New("command contains input redirection metacharacter ('<'): rejected")
	}
	cmd := command
	cmd = strings.ReplaceAll(cmd, "&&", "")
	if strings.Contains(cmd, "&") {
		return errors.New("command contains background operator metacharacter ('&'): rejected")
	}
	return nil
}
