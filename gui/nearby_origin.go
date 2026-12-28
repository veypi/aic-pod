package gui

import (
	"errors"
	"net"
	"net/url"
	"strings"
)

func validateNearbyServerOrigin(raw string) (string, error) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return "", errors.New("nearby server origin must be an http(s) URL without credentials, query or fragment")
	}
	return strings.TrimRight(u.String(), "/"), nil
}

// nearbyServerOrigin 给出可编辑的默认入口建议：仅对本机有意义的 loopback
// 转换为私网地址，保留 scheme、端口和路径；非 loopback 原样返回。
func nearbyServerOrigin(raw string) (string, error) {
	return nearbyServerOriginWithLAN(raw, nearbyLANIPv4)
}

func nearbyServerOriginWithLAN(raw string, lan func() (net.IP, error)) (string, error) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Host == "" {
		return "", errors.New("invalid nearby platform origin")
	}
	hostname := u.Hostname()
	ip := net.ParseIP(hostname)
	if !strings.EqualFold(hostname, "localhost") && (ip == nil || (!ip.IsLoopback() && !ip.IsUnspecified())) {
		return strings.TrimRight(u.String(), "/"), nil
	}
	lanIP, err := lan()
	if err != nil {
		return "", err
	}
	if u.Port() == "" {
		u.Host = lanIP.String()
	} else {
		u.Host = net.JoinHostPort(lanIP.String(), u.Port())
	}
	return strings.TrimRight(u.String(), "/"), nil
}

func nearbyLANIPv4() (net.IP, error) {
	// UDP Dial 不写网络包，只让系统选择默认路由的源地址。默认路由是私网
	// 地址时最符合「同一路由器下的 ESP 访问本机」语义；否则再扫描私网接口。
	conn, err := net.Dial("udp", "192.0.2.1:80")
	if err == nil {
		defer conn.Close()
		if address, ok := conn.LocalAddr().(*net.UDPAddr); ok && address.IP.IsPrivate() {
			return address.IP, nil
		}
	}
	interfaces, err := net.Interfaces()
	if err != nil {
		return nil, err
	}
	for _, iface := range interfaces {
		if iface.Flags&net.FlagUp == 0 || iface.Flags&net.FlagLoopback != 0 {
			continue
		}
		addresses, err := iface.Addrs()
		if err != nil {
			continue
		}
		for _, address := range addresses {
			ip, _, err := net.ParseCIDR(address.String())
			if err == nil && ip.To4() != nil && ip.IsPrivate() {
				return ip, nil
			}
		}
	}
	return nil, errors.New("no private LAN IPv4 address is available for nearby device configuration")
}
