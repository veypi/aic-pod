// 分层配置（2026-12-16 用户定）：global_config.yaml 放本机项与「当前服务器」指针，
// servers/<key>/config.yaml 放该服务器的身份与授权——host、key、四张授权表。
//
// 生效配置 = global 打底 + 当前服务器层覆盖（同名键服务器层赢），因此本机项也可以
// 按服务器覆盖。授权与凭证只写服务器层：新服务器没有存档时就是空 key + 默认授权，
// 不会继承上一个服务器开过的权限（「连 A 开的权限，去 B 还是 A 的」要消除的就是这个）。
package cfg

import (
	"crypto/sha256"
	"encoding/hex"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/veypi/vigo/flags"
	"gopkg.in/yaml.v3"
)

// serverKeys 是「身份与授权」字段（yaml 键）：只写服务器层，不写 global_config.yaml。
// host 不在其中——它同时写在 global（当前服务器指针）与服务器层（自我标识）。
var serverKeys = []string{
	"key",
	"exec_policy", "exec_rules",
	"fs_policy", "fs_rules",
	"net_policy", "net_rules", "net_upstream_proxy",
	"ssh_policy", "ssh_rules",
}

// GlobalPath 返回全局配置文件路径：$HOME/.aic/global_config.yaml。
func GlobalPath() (string, error) {
	dir, err := StateDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "global_config.yaml"), nil
}

// legacyPath 返回分层之前的单文件配置路径（仅迁移用）。
func legacyPath() (string, error) {
	dir, err := StateDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "config.yaml"), nil
}

// ServerKey 把平台地址规范成目录名。HTTPS 根部署保留可读的主机名；HTTP 与非默认端口
// 显式编码，路径部署追加规范化 URL 哈希，避免同主机的不同产品路径共享凭证和授权。
func ServerKey(host string) string {
	h := strings.TrimSpace(host)
	if h == "" {
		return ""
	}
	if !strings.Contains(h, "://") {
		h = "https://" + h
	}
	u, err := url.Parse(h)
	if err != nil || u.Hostname() == "" {
		return ""
	}
	scheme := strings.ToLower(u.Scheme)
	hostname := strings.ToLower(u.Hostname())
	name := strings.ReplaceAll(hostname, ":", "_")
	port := u.Port()
	defaultPort := (scheme == "https" && port == "443") || (scheme == "http" && port == "80")
	if port != "" && !defaultPort {
		name += "_" + port
	}
	if scheme != "https" {
		name += "_" + scheme
	}
	path := strings.TrimSuffix(u.EscapedPath(), "/")
	if path != "" {
		canonical := scheme + "://" + hostname
		if port != "" && !defaultPort {
			canonical += ":" + port
		}
		canonical += path
		sum := sha256.Sum256([]byte(canonical))
		name += "_" + hex.EncodeToString(sum[:4])
	}
	return name
}

// ServerDir 返回某服务器的存档目录：$HOME/.aic/servers/<key>/。
func ServerDir(host string) (string, error) {
	dir, err := StateDir()
	if err != nil {
		return "", err
	}
	key := ServerKey(host)
	if key == "" {
		return "", &InvalidArg{Field: "host", Reason: "empty or invalid server address"}
	}
	return filepath.Join(dir, "servers", key), nil
}

// serverConfigPath 返回某服务器的配置文件路径。
func serverConfigPath(host string) (string, error) {
	dir, err := ServerDir(host)
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "config.yaml"), nil
}

// LoadFile 读出生效配置：default → global_config.yaml → 当前服务器层覆盖。
// 当前服务器 = global 里的 host（全局默认值是 DefaultHost）。
func LoadFile() (*Options, error) {
	o := NewOptions()
	gp, err := GlobalPath()
	if err != nil {
		return nil, err
	}
	issues := flags.LoadCfg(gp, o)
	if strings.TrimSpace(o.Host) != "" {
		if sp, err := serverConfigPath(o.Host); err == nil {
			issues = append(issues, flags.ApplyCfg(sp, o)...)
		}
	}
	o.ApplyConfigIssues(issues)
	o.Normalize()
	return o, nil
}

// Save 按字段归属分流落盘：本机项 + host 写 global_config.yaml；host/key/授权表写
// 当前服务器层。平时它持续把当前服务器的授权写回该服务器存档，因此切换服务器时
// 不需要再显式「存档当前」——各服务器的最新状态一直都在各自目录里。
func Save(o *Options) error {
	o.Normalize()
	if err := saveGlobalOnly(o); err != nil {
		return err
	}
	if strings.TrimSpace(o.Host) == "" {
		return nil
	}
	sp, err := serverConfigPath(o.Host)
	if err != nil {
		return err
	}
	m, err := optionsToMap(o)
	if err != nil {
		return err
	}
	serverMap := pickKeys(m, serverKeys)
	serverMap["host"] = o.Host
	return writeYAML(sp, serverMap)
}

// saveGlobalOnly 只写 global_config.yaml（本机项 + host 指针），不碰服务器层。
// 用于切换服务器：避免把旧服务器的授权写进新服务器的存档。
func saveGlobalOnly(o *Options) error {
	gp, err := GlobalPath()
	if err != nil {
		return err
	}
	m, err := optionsToMap(o)
	if err != nil {
		return err
	}
	return writeYAML(gp, omitKeys(m, serverKeys))
}

// SwitchServer 把当前服务器指针切到 newHost 并返回新服务器的生效配置。
// 它只改 global_config.yaml 的 host——**不把旧服务器的身份与授权写进新服务器的存档**
// （那是「串权限」的根因）：先把当前配置落盘（旧服务器授权写回它自己的存档），
// 再只写 global 的指针，最后重新 LoadFile。新服务器没有存档时就是空 key + 默认授权。
func SwitchServer(newHost string) (*Options, error) {
	newHost = strings.TrimSpace(newHost)
	if err := validateHost(newHost); err != nil {
		return nil, err
	}
	unlock := LockUpdate()
	defer unlock()
	current, err := LoadFile()
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(current.Host) != newHost {
		if err := Save(current); err != nil {
			return nil, err
		}
		current.Host = newHost
		if err := saveGlobalOnly(current); err != nil {
			return nil, err
		}
	}
	return LoadFile()
}

// validateHost 校验平台地址：必须 http(s) 且主机名非空（与 Normalize 的合法域一致，
// 但这里非法要报错而不是回落默认——切换服务器的输入必须显式合法）。
func validateHost(host string) error {
	if host == "" {
		return &InvalidArg{Field: "host", Reason: "empty server address"}
	}
	h := host
	if !strings.Contains(h, "://") {
		h = "https://" + h
	}
	u, err := url.Parse(h)
	if err != nil || u.Hostname() == "" || (u.Scheme != "http" && u.Scheme != "https") {
		return &InvalidArg{Field: "host", Reason: "invalid server address"}
	}
	return nil
}

// optionsToMap 把 Options 转成 yaml 键值表，便于按字段归属拆分。
func optionsToMap(o *Options) (map[string]any, error) {
	b, err := yaml.Marshal(o)
	if err != nil {
		return nil, err
	}
	var m map[string]any
	if err := yaml.Unmarshal(b, &m); err != nil {
		return nil, err
	}
	return m, nil
}

func omitKeys(m map[string]any, keys []string) map[string]any {
	out := make(map[string]any, len(m))
	for k, v := range m {
		out[k] = v
	}
	for _, k := range keys {
		delete(out, k)
	}
	return out
}

func pickKeys(m map[string]any, keys []string) map[string]any {
	out := make(map[string]any, len(keys))
	for _, k := range keys {
		if v, ok := m[k]; ok {
			out[k] = v
		}
	}
	return out
}

// writeYAML 原子写 + 0600（服务器层含设备凭证）。
func writeYAML(path string, m map[string]any) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	if err := flags.DumpCfg(path, m); err != nil {
		return err
	}
	return os.Chmod(path, 0o600)
}

// MigrateLegacy 把分层之前的单一 config.yaml 拆成 global + 当前服务器层，旧文件改名
// .migrated 备份（内容已完整落到新结构）。只在没有旧文件或已是新结构时跳过。
func MigrateLegacy() error {
	lp, err := legacyPath()
	if err != nil {
		return err
	}
	if _, err := os.Stat(lp); err != nil {
		return nil // 没有旧配置
	}
	gp, err := GlobalPath()
	if err != nil {
		return err
	}
	if _, err := os.Stat(gp); err == nil {
		return nil // 已是新结构
	}
	o := NewOptions()
	o.ApplyConfigIssues(flags.LoadCfg(lp, o))
	if err := Save(o); err != nil {
		return err
	}
	return os.Rename(lp, lp+".migrated")
}

// ServerInfo 是一个历史服务器条目（设置页地址列表的数据源）。
type ServerInfo struct {
	Key  string `json:"key"`  // 目录名（servers/<key>）
	Host string `json:"host"` // 完整地址
}

// ListServers 列出连过的服务器（servers/ 下每个存档的 host 字段，按地址排序）。
// 同一地址按当前 ServerKey 去重：历史上 key 规则改过（如补 _http 后缀），老目录可能
// 与新目录并存，优先保留规范目录条目，孤儿目录不重复展示也不擅自删除。
func ListServers() ([]ServerInfo, error) {
	dir, err := StateDir()
	if err != nil {
		return nil, err
	}
	entries, err := os.ReadDir(filepath.Join(dir, "servers"))
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	type item struct {
		info      ServerInfo
		canonical bool
	}
	byKey := map[string]item{}
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		host := readServerHost(filepath.Join(dir, "servers", e.Name(), "config.yaml"))
		if host == "" {
			continue
		}
		canonicalKey := ServerKey(host)
		canonical := e.Name() == canonicalKey
		dedup := canonicalKey
		if dedup == "" {
			dedup = host
		}
		if prev, ok := byKey[dedup]; ok && prev.canonical == canonical {
			continue
		}
		byKey[dedup] = item{info: ServerInfo{Key: e.Name(), Host: host}, canonical: canonical}
	}
	out := make([]ServerInfo, 0, len(byKey))
	for _, v := range byKey {
		out = append(out, v.info)
	}
	// 目录名不一定按地址字典序（scheme 后缀、hash 后缀），显式按地址排序。
	sort.Slice(out, func(i, j int) bool { return out[i].Host < out[j].Host })
	return out, nil
}

// readServerHost 读服务器存档里的完整地址（目录名只有 host[:port]，scheme 在这里取回）。
func readServerHost(path string) string {
	b, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	var v struct {
		Host string `yaml:"host"`
	}
	if err := yaml.Unmarshal(b, &v); err != nil {
		return ""
	}
	return strings.TrimSpace(v.Host)
}
