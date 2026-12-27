package protocol

import (
	"fmt"
	"strings"
)

// ConnectProtocolVersion 是设备客户端 → 平台的接入协议版本（纯版本号，独立于
// tool_protocols 传输/能力标签，也独立于客户端自身软件版本 client_version）。
// 客户端在 NATS CONNECT 握手时通过 name = "aic/<version>/<instance>" 声明，
// 平台在 auth callout（请求连接权限）阶段校验，不兼容直接拒连。
const ConnectProtocolVersion = "1"

const connectNameScheme = "aic"

// ConnectClientName 生成 CONNECT name（aic/<protocolVersion>/<instance>）。
func ConnectClientName(instance string) string {
	return connectNameScheme + "/" + ConnectProtocolVersion + "/" + instance
}

// ParseConnectProtocolVersion 从 CONNECT name 解析协议版本段。
// 合法形态：aic/<非空版本>/<非空实例标识>（实例标识允许含 / 路径段）。
func ParseConnectProtocolVersion(clientName string) (string, error) {
	if clientName == "" || clientName != strings.TrimSpace(clientName) {
		return "", fmt.Errorf("invalid client protocol declaration")
	}
	parts := strings.Split(clientName, "/")
	if len(parts) < 3 || parts[0] != connectNameScheme || parts[1] == "" || parts[2] == "" {
		return "", fmt.Errorf("invalid client protocol name %q", clientName)
	}
	for _, seg := range parts[1:] {
		if strings.ContainsAny(seg, " \t\r\n") {
			return "", fmt.Errorf("whitespace in client protocol name")
		}
	}
	return parts[1], nil
}
