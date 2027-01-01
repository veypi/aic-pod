package gui

import (
	"bytes"
	"context"
	_ "embed"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"runtime/debug"
	"strings"
	"sync"
	"time"

	"github.com/egoist/mygo"
	"github.com/veypi/aic-pod/core/cfg"
	"github.com/veypi/aic-pod/core/nearby"
	"github.com/veypi/vigo/logv"
)

//go:embed bridge.js
var bridgeJS string

// prefValue 是 theme.changed / locale.changed 事件与 *_get / *_set 的载荷。
type prefValue struct {
	Value string `json:"value"`
}

var (
	themeChanged  = mygo.NewEvent[prefValue]("theme.changed")
	localeChanged = mygo.NewEvent[prefValue]("locale.changed")
)

// hostCapabilities 是 window.aicHost.capabilities 的唯一事实源（注入 bridge.js）。
// 未声明的能力，平台页 shared/client-host.js 会直接拒绝调用。
func hostCapabilities() map[string]bool {
	return map[string]bool{
		"auth":          true,
		"settings":      true,
		"share":         false,
		"clipboard":     true,
		"files":         true,
		"notify":        true,
		"external":      true,
		"deeplink":      false,
		"theme":         true,
		"locale":        true,
		"uiBridge":      true,
		"accountDelete": false,
		"nearby":        nearby.BLESupported(),
	}
}

// desktopScript 把能力表、偏好快照与标签会话恢复项注入 bridge.js：页面脚本执行前同步可得。
func desktopScript(p preferences, boot *tabSessionBoot) string {
	caps, _ := json.Marshal(hostCapabilities())
	prefs, _ := json.Marshal(p)
	tab, _ := json.Marshal(boot)
	var hid any
	if appHost != nil {
		if id := appHost.getHostID(); id != "" {
			hid = id
		}
	}
	hidJSON, _ := json.Marshal(hid)
	s := strings.Replace(bridgeJS, "__CAPABILITIES__", string(caps), 1)
	s = strings.Replace(s, "__PREFERENCES__", string(prefs), 1)
	s = strings.Replace(s, "__TAB_SESSION__", string(tab), 1)
	return strings.Replace(s, "__HOST_ID__", string(hidJSON), 1)
}

// Host 是平台页可调用的 App 能力（window.aicHost v1 的 Go 侧，见 bridge.js）。
// 页面被信任（TrustedOrigins）后才能调用，所以只绑定 Host 与 Desktop 两个服务。
type Host struct {
	mu          sync.Mutex
	prefs       preferences
	web         *mygo.Session
	win         *mygo.Window
	hostID      string
	logged      bool
	emit        func(kind, value string) // 偏好变更广播（测试可注入）
	nearby      *nearbyController
	toolStreams *hostToolStreamTable
}

func newHost(prefs preferences) *Host {
	return &Host{prefs: prefs, emit: broadcastPreference, nearby: newNearbyController(), toolStreams: newHostToolStreamTable()}
}

func broadcastPreference(kind, value string) {
	if kind == "theme" {
		applyTheme(value) // 原生窗口（登录页等）跟着切
		_ = themeChanged.Broadcast(prefValue{Value: value})
		return
	}
	_ = localeChanged.Broadcast(prefValue{Value: value})
}

// attach 窗口建好后接上会话与窗口（文件对话框的父窗口、files_save 取会话 cookie）。
func (h *Host) attach(web *mygo.Session, win *mygo.Window) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.web, h.win = web, win
}

func (h *Host) setHostID(id string) {
	h.mu.Lock()
	h.hostID = id
	h.mu.Unlock()
}

func (h *Host) getHostID() string {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.hostID
}

func hostIDPageScript(id string) string {
	b, _ := json.Marshal(id)
	return "if(window.aicHost){window.aicHost.host_id=" + string(b) + ";} return true"
}

func (h *Host) pushHostIDToPage(id string) {
	win := h.window()
	if win == nil || win.Page() == nil {
		return
	}
	_, _ = win.Page().Eval(hostIDPageScript(id))
}

func (h *Host) window() *mygo.Window {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.win
}

func (h *Host) session() *mygo.Session {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.web
}

// Call 分发 aicHost.call 的方法名（页面侧已按 capabilities 过滤）。
func (h *Host) Call(method string, params json.RawMessage) (result any, err error) {
	defer func() {
		if recovered := recover(); recovered != nil {
			logv.Error().Msgf("aicHost %s panic: %v\n%s", method, recovered, debug.Stack())
			result = nil
			err = fmt.Errorf("aicHost %s failed: %v", method, recovered)
		}
	}()
	h.note(method)
	ok := map[string]any{"ok": true}
	switch method {
	case "host_tool_exec":
		var p hostExecParams
		if err := decode(params, &p); err != nil {
			return nil, err
		}
		return hostToolExec(p.Target, p)
	case "host_fs_call":
		var p hostFSParams
		if err := decode(params, &p); err != nil {
			return nil, err
		}
		return hostFSCall(p)
	case "host_stream_open":
		return h.hostStreamOpen(params)
	case "host_stream_send":
		return h.hostStreamSend(params)
	case "host_stream_close":
		return h.hostStreamClose(params)
	case "host_sub", "host_unsub", "host_pub", "host_request", "host_status":
		return hostBridgeCall(method, params)
	case "app_info":
		origin, _ := platform()
		nearbyOrigin, _ := nearbyServerOrigin(origin) // 仅作页面可编辑的初始建议，不作强制入口。
		return map[string]any{"version": cfg.Version, "platform": "desktop", "build": cfg.Version, "nearby_server_origin": nearbyOrigin}, nil
	case "page_error":
		logv.Warn().Msgf("page error: %s", string(params))
		return ok, nil
	case "tab_session_save":
		return savePageTabSession(params)
	case "external_open":
		raw, err := externalURL(params)
		if err != nil {
			return nil, err
		}
		if err := mygo.Shell.OpenExternal(raw); err != nil {
			return nil, err
		}
		return ok, nil
	case "theme_get", "locale_get":
		kind := strings.TrimSuffix(method, "_get")
		return map[string]any{"value": h.preference(kind)}, nil
	case "theme_set", "locale_set":
		return h.setPreference(strings.TrimSuffix(method, "_set"), params)
	case "clipboard_write":
		var p struct {
			Text string `json:"text"`
		}
		if err := decode(params, &p); err != nil {
			return nil, err
		}
		mygo.Clipboard.WriteText(p.Text)
		return ok, nil
	case "clipboard_read":
		return map[string]any{"text": mygo.Clipboard.ReadText()}, nil
	case "files_pick":
		return h.filesPick(params)
	case "files_save":
		return h.filesSave(params)
	case "notify":
		var p struct {
			Title string `json:"title"`
			Body  string `json:"body"`
		}
		if err := decode(params, &p); err != nil {
			return nil, err
		}
		if err := mygo.NewNotification(mygo.NotificationOptions{Title: p.Title, Body: p.Body}).Show(); err != nil {
			return nil, err
		}
		return ok, nil
	case "auth_state":
		return authState(), nil
	case "auth_refresh":
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		if err := appAuth.refresh(ctx); err != nil {
			// 刷新失败不抛异常：语义是「本次没续上」，页面据此走 /me 复核。
			return map[string]any{
				"signedIn": false, "refreshFailed": true,
				"error": map[string]any{"message": err.Error(), "code": authCode(err)},
			}, nil
		}
		// 只回登录态，不回 user：原生只拿得到 uid，那份 user 是残缺的（没有头像、
		// 昵称、权限），页面拿它覆盖 /me 的完整资料就会把资料抹掉。资料以 /me 为准。
		return map[string]any{"signedIn": true}, nil
	case "auth_sign_out":
		h.nearby.close()
		signOutAll()
		closeSettings() // 设置窗里的账户状态随之作废
		return ok, nil
	case "auth_open_login":
		openLogin()
		return ok, nil
	case "settings_open":
		openSettings()
		return ok, nil
	case "nearby_scan":
		return h.nearby.scan(params)
	case "nearby_configure":
		return h.nearby.configure(params)
	case "nearby_detach":
		return h.nearby.detach(params)
	}
	return nil, fmt.Errorf("unsupported aicHost method: %s", method)
}

// note 第一次被调用时记一行：桥确实接通了（排查「页面为什么走纯 Web 降级」）。
func (h *Host) note(method string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.logged {
		return
	}
	h.logged = true
	logv.Info().Msgf("aicHost bridge active (first call: %s)", method)
}

func (h *Host) preference(kind string) string {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.prefs.get(kind)
}

// setPreference 应用一项设备偏好：校验 → 落盘 → 变了才广播；返回生效值 {value}。
func (h *Host) setPreference(kind string, params json.RawMessage) (any, error) {
	var p struct {
		Value *string `json:"value"`
	}
	if err := decode(params, &p); err != nil {
		return nil, err
	}
	if p.Value == nil {
		return nil, fmt.Errorf("%s_set: 缺少 value", kind)
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.prefs.get(kind) == *p.Value {
		return map[string]any{"value": *p.Value}, nil
	}
	next := h.prefs
	if err := next.set(kind, *p.Value); err != nil {
		return nil, err
	}
	if err := next.save(); err != nil {
		return nil, err
	}
	h.prefs = next
	h.emit(kind, *p.Value)
	return map[string]any{"value": *p.Value}, nil
}

// filesPick 打开原生文件选择框，返回 /fs/{host_id}/… 引用（页面据此判断归属）。
func (h *Host) filesPick(params json.RawMessage) (any, error) {
	var p struct {
		Multiple  bool `json:"multiple"`
		Directory bool `json:"directory"`
	}
	if err := decode(params, &p); err != nil {
		return nil, err
	}
	paths, err := mygo.Dialog.Open(mygo.OpenDialogOptions{Parent: h.window(), Multiple: p.Multiple, Directory: p.Directory})
	if err != nil {
		return nil, err
	}
	id := h.getHostID()
	if id == "" {
		return nil, errors.New("本机 Host 尚未就绪，无法生成 /fs 引用")
	}
	refs := make([]string, 0, len(paths))
	for _, path := range paths {
		refs = append(refs, "/fs/"+id+path)
	}
	return refs, nil
}

// filesSave 另存文件：cloud 引用走平台 raw HTTP 流式下载；host/web_ 文件由前端经统一 $fs 读出真实字节后以 data_base64 传入。
// （绝不 HTTP GET /fs/{host_id}——非 cloud 的 /fs 路由是 SPA 壳 HTML。）
func (h *Host) filesSave(params json.RawMessage) (any, error) {
	var p struct {
		Name       string  `json:"name"`
		Source     string  `json:"source"`
		DataBase64 *string `json:"data_base64"`
	}
	if err := decode(params, &p); err != nil {
		return nil, err
	}
	if p.Source == "" && p.DataBase64 == nil {
		return nil, errors.New("files_save: 缺少 source 或 data_base64")
	}
	target, err := mygo.Dialog.Save(mygo.SaveDialogOptions{Parent: h.window(), DefaultPath: defaultSavePath(p.Name)})
	if err != nil {
		return nil, err
	}
	if target == "" {
		return map[string]any{"ok": false}, nil // 用户取消
	}
	var reader io.ReadCloser
	if p.DataBase64 != nil {
		if len(*p.DataBase64) > 96<<20 {
			return nil, errors.New("files_save: data_base64 超过 64MB 上限")
		}
		b, err := base64.StdEncoding.DecodeString(*p.DataBase64)
		if err != nil {
			return nil, fmt.Errorf("files_save: data_base64 解码失败: %w", err)
		}
		reader = io.NopCloser(bytes.NewReader(b))
	} else {
		reader, err = h.fetchCloudRef(p.Source)
		if err != nil {
			return nil, err
		}
	}
	defer reader.Close()
	f, err := os.OpenFile(target, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	if _, err := io.Copy(f, reader); err != nil {
		return nil, err
	}
	return map[string]any{"ok": true, "path": target}, nil
}

// fetchCloudRef 取 /fs/cloud/... 引用的字节流（平台 raw handler）。
func (h *Host) fetchCloudRef(ref string) (io.ReadCloser, error) {
	if !strings.HasPrefix(ref, "/fs/cloud/") {
		return nil, fmt.Errorf("files_save: 非 cloud 来源请由前端经 $fs 读取后传 data_base64: %q", ref)
	}
	web := h.session()
	if web == nil {
		return nil, errors.New("会话未就绪")
	}
	req, err := http.NewRequest(http.MethodGet, strings.TrimRight(cfg.Global.Host, "/")+ref, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/octet-stream")
	req.Header.Set("x-no-fallback", "1")
	cookies, err := web.Cookies.List(mygo.CookieFilter{URL: cfg.Global.HomeURL()})
	if err != nil {
		return nil, err
	}
	for _, c := range cookies {
		req.AddCookie(&http.Cookie{Name: c.Name, Value: c.Value})
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode/100 != 2 {
		resp.Body.Close()
		return nil, fmt.Errorf("files_save: %s 返回 HTTP %d", ref, resp.StatusCode)
	}
	return resp.Body, nil
}

func defaultSavePath(name string) string {
	if name == "" {
		return ""
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return name
	}
	return filepath.Join(home, "Downloads", filepath.Base(name))
}

// decode 解析可选的 JSON 入参（null / 空视为零值）。
func decode(params json.RawMessage, v any) error {
	if len(params) == 0 || string(params) == "null" {
		return nil
	}
	if err := json.Unmarshal(params, v); err != nil {
		return fmt.Errorf("invalid params: %w", err)
	}
	return nil
}

// authState 是 aicHost auth_state 的返回：登录态来自 web 会话的 cookie。
func authState() map[string]any {
	if !appAuth.signedIn() {
		return map[string]any{"signedIn": false, "user": nil}
	}
	return map[string]any{"signedIn": true, "user": map[string]any{"id": appAuth.uid()}}
}

// authCode 取平台业务码（非认证错误为 0）。
func authCode(err error) int {
	var e *authError
	if errors.As(err, &e) {
		return e.Code
	}
	return 0
}

// externalURL 取 external_open 的链接：{url: ...} 或裸字符串；只放行 http(s)。
func externalURL(params json.RawMessage) (string, error) {
	var raw string
	if len(params) > 0 && params[0] == '"' {
		_ = json.Unmarshal(params, &raw)
	} else {
		var p struct {
			URL string `json:"url"`
		}
		_ = json.Unmarshal(params, &p)
		raw = p.URL
	}
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return "", fmt.Errorf("external_open: 只允许 http(s) 链接：%q", raw)
	}
	return raw, nil
}
