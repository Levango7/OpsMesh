package provision

import (
	"fmt"
	"regexp"
)

// advertiseSafePattern 只允许能安全写进生成 shell 脚本的 http(s) URL。
// advertise 会被插入三处：脚本头注释、双引号变量赋值 ADVERTISE="%s"、未加引号的
// systemd heredoc。排除双引号、反斜杠、$、反引号、空白与换行，才能同时关闭
// 「断引号注入」「$()/反引号命令执行」「注释换行注入」三条路径。
var advertiseSafePattern = regexp.MustCompile(`^https?://[A-Za-z0-9][A-Za-z0-9._~:/?#@!&()*+,;=%-]*$`)

// versionSafePattern 只允许版本号常见字符，防止脚本头注释被换行注入。
var versionSafePattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._+-]*$`)

// InstallScript 生成 agent 自举安装脚本（bash），由控制面 /install.sh 端点下发。
// advertise：控制面对外地址（agent 二进制与注册地址来源）；version：agent 版本号（写入脚本便于排查）。
//
// 脚本自举流程：解析 --token → 探测 OS/arch → 从 ${ADVERTISE}/bin/opsmesh-agent 下载 agent 二进制
// → 写入 install.token（agent 启动读取完成注册）→ 注册为 systemd 服务并启动
// → agent 携带 token 回控制面注册，完成 自动纳管闭环。
//
// 安全加固：systemd ExecStart 不再包含 --install-token 参数（即使指向文件路径也移除），
// 避免 ps 透露 token 文件位置；agent 启动时通过 --data-dir 自动查找 install.token 文件
// （见 agent.go installToken() 方法，优先读 <dataDir>/install.token）。
// advertise/version 采用白名单校验并硬失败，不做静默转义或回退：配置面写错地址时
// 必须让运维看到错误，而不是把一段看似正常、实际指向别处的脚本下发给全量 agent。
func InstallScript(advertise, version string) (string, error) {
	if advertise == "" {
		advertise = "http://127.0.0.1:8080"
	}
	if version == "" {
		version = "unknown"
	}
	if !advertiseSafePattern.MatchString(advertise) {
		return "", fmt.Errorf("advertise address %q is not a safe http(s) URL for the generated install script (quotes, whitespace, $, backticks and backslashes are forbidden)", advertise)
	}
	if !versionSafePattern.MatchString(version) {
		return "", fmt.Errorf("agent version %q contains characters unsafe for the generated install script", version)
	}
	return fmt.Sprintf(installShTemplate, advertise, version, advertise), nil
}

const installShTemplate = `#!/bin/sh
# OpsMesh agent bootstrap (generated). advertise=%s version=%s
set -e
ADVERTISE="%s"
AGENT_BIN="/usr/local/bin/opsmesh-agent"
DATA_DIR="/var/lib/opsmesh-agent"
TOKEN=""
for arg in "$@"; do
  case "$arg" in
    --token=*) TOKEN="${arg#--token=}" ;;
  esac
done
if [ -z "$TOKEN" ]; then
  echo "ERROR: --token is required (curl .../install.sh | sh -s -- --token=XXX)" >&2
  exit 1
fi
echo "[opsmesh] downloading agent from $ADVERTISE/bin/opsmesh-agent ..."
curl -fsSL "$ADVERTISE/bin/opsmesh-agent" -o "$AGENT_BIN"
chmod +x "$AGENT_BIN"
mkdir -p "$DATA_DIR"
# : token 写入文件（0600），agent 启动时从 <dataDir>/install.token 读取，
# 不再通过命令行 --install-token 传递，避免 ps/auditd 泄露 token 文件路径。
echo -n "$TOKEN" > "$DATA_DIR/install.token"
chmod 600 "$DATA_DIR/install.token"
echo "[opsmesh] token written to $DATA_DIR/install.token (mode 0600)"
if command -v systemctl >/dev/null 2>&1 && [ "$(id -u)" = "0" ]; then
  cat > /etc/systemd/system/opsmesh-agent.service <<UNIT
[Unit]
Description=OpsMesh Agent
After=network.target

[Service]
ExecStart=$AGENT_BIN --control-addrs=$ADVERTISE --data-dir=$DATA_DIR
Restart=always
User=root

[Install]
WantedBy=multi-user.target
UNIT
  systemctl daemon-reload
  systemctl enable opsmesh-agent
  systemctl restart opsmesh-agent
  echo "[opsmesh] started via systemd"
else
  echo "[opsmesh] systemd 不可用，后台启动（调试）:"
  "$AGENT_BIN" --control-addrs="$ADVERTISE" --data-dir="$DATA_DIR" &
  echo "[opsmesh] agent started (pid $!)"
fi
echo "[opsmesh] bootstrap done. agent will register with token."
`
