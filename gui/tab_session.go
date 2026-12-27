package gui

import (
	"context"
	"encoding/json"
	"errors"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/veypi/aic-pod/core/cfg"
	"github.com/veypi/vigo/logv"
)

// 标签会话与浏览器单个标签页等价：保存最后站内地址和该标签的 Profile 工作副本。
// 它不写 UFS 正式 Profile；只有新建 WebView（进程重启）时才恢复。
const (
	maxTabSessionURLLen = 8192
	maxTabSessionBytes  = 4 << 20
)

type tabSessionRecord struct {
	UID     string `json:"uid"`
	URL     string `json:"url"`
	Session string `json:"session"`
}

// tabSessionBoot 是注入给新 WebView 的一次性恢复数据（不带 uid）。
type tabSessionBoot struct {
	URL     string `json:"url"`
	Session string `json:"session"`
}

var tabSessionMu sync.Mutex

// normalizeTabPath 只接受站内相对路径（pathname + search + hash），排除登录与接口端点。
func normalizeTabPath(raw string) (string, error) {
	if raw == "" || len(raw) > maxTabSessionURLLen || strings.ContainsAny(raw, "\\ \t\r\n") {
		return "", errors.New("invalid tab session URL")
	}
	u, err := url.Parse(raw)
	if err != nil || u.IsAbs() || u.Opaque != "" || u.Host != "" || u.User != nil {
		return "", errors.New("tab session URL must be relative")
	}
	p := u.Path
	if !strings.HasPrefix(p, "/") || strings.HasPrefix(p, "//") ||
		p == "/login" || p == "/logout" || p == "/vb" || strings.HasPrefix(p, "/vb/") {
		return "", errors.New("tab session URL path is not restorable")
	}
	return u.String(), nil
}

func validTabSessionPayload(raw string) bool {
	if raw == "" {
		return true // 早期 URL 变化先于 Profile 写入时允许只记地址
	}
	if len(raw) > maxTabSessionBytes {
		return false
	}
	var doc struct {
		V int `json:"v"`
	}
	return json.Unmarshal([]byte(raw), &doc) == nil && doc.V == 1
}

func readTabSessionsLocked(dir string) (map[string]tabSessionRecord, error) {
	b, err := os.ReadFile(filepath.Join(dir, "tab_sessions.json"))
	if errors.Is(err, os.ErrNotExist) {
		return map[string]tabSessionRecord{}, nil
	}
	if err != nil {
		return nil, err
	}
	out := map[string]tabSessionRecord{}
	if err := json.Unmarshal(b, &out); err != nil {
		return nil, err
	}
	if out == nil {
		out = map[string]tabSessionRecord{}
	}
	return out, nil
}

func writeTabSessionsLocked(dir string, items map[string]tabSessionRecord) error {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	b, err := json.Marshal(items)
	if err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(dir, "tab_sessions.json"), b, 0o600)
}

func loadTabSession(serverOrigin, uid string) (*tabSessionRecord, bool) {
	if serverOrigin == "" || uid == "" {
		return nil, false
	}
	dir, err := cfg.StateDir()
	if err != nil {
		return nil, false
	}
	tabSessionMu.Lock()
	defer tabSessionMu.Unlock()
	items, err := readTabSessionsLocked(dir)
	if err != nil {
		return nil, false
	}
	rec, ok := items[serverOrigin]
	if !ok || rec.UID != uid {
		return nil, false
	}
	path, err := normalizeTabPath(rec.URL)
	if err != nil || !validTabSessionPayload(rec.Session) {
		return nil, false
	}
	rec.URL = path
	return &rec, true
}

func saveTabSession(serverOrigin, uid, rawURL, session string) error {
	if serverOrigin == "" || uid == "" {
		return errors.New("tab session requires server and signed-in uid")
	}
	path, err := normalizeTabPath(rawURL)
	if err != nil {
		return err
	}
	if !validTabSessionPayload(session) {
		return errors.New("invalid tab session payload")
	}
	dir, err := cfg.StateDir()
	if err != nil {
		return err
	}
	tabSessionMu.Lock()
	defer tabSessionMu.Unlock()
	items, err := readTabSessionsLocked(dir)
	if err != nil {
		// 本机缓存损坏不阻塞新会话落盘，新值直接覆盖损坏文件。
		items = map[string]tabSessionRecord{}
	}
	items[serverOrigin] = tabSessionRecord{UID: uid, URL: path, Session: session}
	return writeTabSessionsLocked(dir, items)
}

func clearTabSession(serverOrigin string) {
	dir, err := cfg.StateDir()
	if err != nil {
		return
	}
	tabSessionMu.Lock()
	defer tabSessionMu.Unlock()
	items, err := readTabSessionsLocked(dir)
	if err != nil {
		return
	}
	if _, ok := items[serverOrigin]; !ok {
		return
	}
	delete(items, serverOrigin)
	_ = writeTabSessionsLocked(dir, items)
}

// workspaceStart 计算新主窗口的初始地址：有当前账号的本标签存档则直接恢复该地址。
func workspaceStart(home string) (string, *tabSessionBoot) {
	origin := originOf(home)
	if appAuth != nil && appAuth.signedIn() {
		if rec, ok := loadTabSession(origin, appAuth.uid()); ok {
			base, err1 := url.Parse(origin + "/")
			ref, err2 := url.Parse(rec.URL)
			if err1 == nil && err2 == nil {
				target := base.ResolveReference(ref).String()
				if originOf(target) == origin {
					return target, &tabSessionBoot{URL: rec.URL, Session: rec.Session}
				}
			}
		}
	}
	return home, nil
}

// clearLiveTabSession 在登出隐藏主窗前清掉内存里的标签工作副本：桌面关窗只隐藏，
// 不像移动壳卸载 WebView，不主动清会让下一个登录账号继承旧 sessionStorage。
func clearLiveTabSession() {
	w := main.Load()
	if w == nil || w.IsDestroyed() || w.Page() == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if _, err := w.Page().EvalContext(ctx,
		`sessionStorage.removeItem("aic.profile.session"); true`); err != nil {
		logv.Debug().Msgf("clear live tab sessionStorage skipped: %v", err)
	}
}

// savePageTabSession 处理注入脚本上报的标签会话；登出/切账号后的迟到上报直接忽略。
func savePageTabSession(params json.RawMessage) (any, error) {
	var p struct {
		URL     string `json:"url"`
		Session string `json:"session"`
	}
	if err := decode(params, &p); err != nil {
		return nil, err
	}
	ok := map[string]any{"ok": true}
	if appAuth == nil || !appAuth.signedIn() {
		return ok, nil
	}
	uid := appAuth.uid()
	if uid == "" {
		return ok, nil
	}
	origin := originOf(cfg.Global.HomeURL())
	if err := saveTabSession(origin, uid, p.URL, p.Session); err != nil {
		return nil, err
	}
	return ok, nil
}
