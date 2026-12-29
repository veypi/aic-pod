package protocol

import (
	"fmt"
	"strconv"
	"strings"
)

const (
	protocolLabelPrefix = "aic/"
	connectNameScheme   = "aic"
)

// ConnectProtocolVersion 是平台要求的最低 AIC 协议版本标签（全平台唯一协议版本标签，
// 形如 "aic/1" 或 "aic/1.1"）。客户端在 NATS CONNECT name 声明
// "<ConnectProtocolVersion>/<instance>"（如 "aic/1/<host_id>"），服务端剥掉 "aic/"
// 前缀后按点分数字段数值比较，要求 client >= min（如 aic/1 < aic/1.1、aic/1.10 > aic/1.2）；
// 低于最低版本在 auth callout 阶段拒连。client_version 软件版本不参与门禁。
const ConnectProtocolVersion = "aic/1"

// ToolProtocol 是工具信封（NATS / RTC / HTTP proxy / Web UI 共用）的 Request/Response.protocol
// 值与 NATS 签名 HMAC 域分隔前缀，取 ConnectProtocolVersion 的主版本族标签（如 "aic/1"）。
// 同一主版本族内信封格式兼容：min 升到 "aic/1.1" 时门禁只挡低于 1.1 的客户端，而 >= 门禁放行的
// 同族客户端（如 aic/1.1 与 aic/1.2）继续共用 ToolProtocol="aic/1" 互签。
var ToolProtocol = protocolFamilyTag(ConnectProtocolVersion)

// ConnectProtocolUpgradeCode 是服务端因客户端协议版本低于最低要求而拒连时的固定错误标识。
// 客户端据此停止自动重连并提示升级客户端。
const ConnectProtocolUpgradeCode = "protocol_upgrade_required"

func protocolFamilyTag(versionLabel string) string {
	numeric := strings.TrimPrefix(versionLabel, protocolLabelPrefix)
	major := numeric
	if i := strings.IndexByte(major, '.'); i >= 0 {
		major = major[:i]
	}
	return protocolLabelPrefix + major
}

func parseVersionSegments(v string) ([]uint64, error) {
	parts := strings.Split(v, ".")
	out := make([]uint64, 0, len(parts))
	for _, p := range parts {
		if p == "" {
			return nil, fmt.Errorf("invalid protocol version %q", v)
		}
		for _, r := range p {
			if r < '0' || r > '9' {
				return nil, fmt.Errorf("invalid protocol version %q", v)
			}
		}
		n, err := strconv.ParseUint(p, 10, 63)
		if err != nil {
			return nil, fmt.Errorf("invalid protocol version %q", v)
		}
		out = append(out, n)
	}
	return out, nil
}

func parseVersionLabel(label string) (string, error) {
	if label == "" || label != strings.TrimSpace(label) || !strings.HasPrefix(label, protocolLabelPrefix) {
		return "", fmt.Errorf("invalid protocol version label %q", label)
	}
	numeric := strings.TrimPrefix(label, protocolLabelPrefix)
	if _, err := parseVersionSegments(numeric); err != nil {
		return "", err
	}
	return numeric, nil
}

// IsProtocolVersionLabel 报告 label 是否是合法的完整协议版本标签（"aic/" 前缀 + 点分纯数字段）。
func IsProtocolVersionLabel(label string) bool {
	_, err := parseVersionLabel(label)
	return err == nil
}

// CompareProtocolVersion 比较两个完整协议版本标签（如 "aic/1.10" > "aic/1.2"、"aic/1" == "aic/1.0"）；
// 标签不带 "aic/" 前缀或数字格式非法时返回 error。
func CompareProtocolVersion(a, b string) (int, error) {
	aNum, err := parseVersionLabel(a)
	if err != nil {
		return 0, err
	}
	bNum, err := parseVersionLabel(b)
	if err != nil {
		return 0, err
	}
	av, _ := parseVersionSegments(aNum)
	bv, _ := parseVersionSegments(bNum)
	n := len(av)
	if len(bv) > n {
		n = len(bv)
	}
	for i := 0; i < n; i++ {
		var x, y uint64
		if i < len(av) {
			x = av[i]
		}
		if i < len(bv) {
			y = bv[i]
		}
		if x < y {
			return -1, nil
		}
		if x > y {
			return 1, nil
		}
	}
	return 0, nil
}

// ProtocolVersionAtLeast 报告完整版本标签 clientVer 是否满足 >= minVer（任一标签格式非法返回 false）。
func ProtocolVersionAtLeast(clientVer, minVer string) bool {
	cmp, err := CompareProtocolVersion(clientVer, minVer)
	return err == nil && cmp >= 0
}

// ProtocolVersionUpgradeError 构造版本过低拒连文案（带固定标识与完整版本标签，如 aic/1.1 与 aic/1）。
func ProtocolVersionUpgradeError(minVer, clientVer string) string {
	return fmt.Sprintf("%s: server requires protocol >= %s, client is %s; please upgrade client", ConnectProtocolUpgradeCode, minVer, clientVer)
}

// IsProtocolUpgradeRequired 判断连接错误文本是否属于协议版本过低被拒。
func IsProtocolUpgradeRequired(msg string) bool {
	return strings.Contains(msg, ConnectProtocolUpgradeCode)
}

// ConnectClientName 生成 CONNECT name（"<完整版本标签>/<instance>"，当前形如 "aic/1/<instance>"）。
func ConnectClientName(instance string) string {
	return ConnectProtocolVersion + "/" + instance
}

// ParseConnectProtocolVersion 从 CONNECT name（"aic/<数字版本段>/<instance>"）解析并返回
// 完整协议版本标签（如 "aic/1" 或 "aic/1.1"）。
func ParseConnectProtocolVersion(clientName string) (string, error) {
	if clientName == "" || clientName != strings.TrimSpace(clientName) {
		return "", fmt.Errorf("invalid client protocol declaration")
	}
	parts := strings.Split(clientName, "/")
	if len(parts) < 3 || parts[0] != connectNameScheme || parts[2] == "" {
		return "", fmt.Errorf("invalid client protocol name %q", clientName)
	}
	if _, err := parseVersionSegments(parts[1]); err != nil {
		return "", fmt.Errorf("invalid client protocol version in %q", clientName)
	}
	for _, seg := range parts[2:] {
		if seg == "" || strings.ContainsAny(seg, " \t\r\n") {
			return "", fmt.Errorf("whitespace or empty segment in client protocol name")
		}
	}
	return protocolLabelPrefix + parts[1], nil
}
