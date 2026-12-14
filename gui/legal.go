package gui

import (
	"encoding/json"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/veypi/aic-pod/core/cfg"
)

// legalDoc 是一份需要用户同意的协议（用户协议 / 隐私政策）。
type legalDoc struct {
	Kind string `json:"kind"` // terms | privacy
	URL  string `json:"url"`
}

// legalDocsFrom 从配置里取需要用户同意的协议（auth.legal.terms_url / auth.legal.privacy_url）；
// 没配的跳过，两份都没配就不要求同意。
func legalDocsFrom(vb map[string]json.RawMessage) []legalDoc {
	base, err := platform()
	if err != nil {
		return nil
	}
	var docs []legalDoc
	for _, d := range []struct{ kind, key string }{
		{"terms", "auth.legal.terms_url"},
		{"privacy", "auth.legal.privacy_url"},
	} {
		var v string
		_ = decodeConfig(vb, d.key, &v)
		if v = strings.TrimSpace(v); v != "" {
			docs = append(docs, legalDoc{Kind: d.kind, URL: absoluteURL(base, v)})
		}
	}
	return docs
}

// absoluteURL 把站内相对路径补成绝对地址（协议链接在系统浏览器里打开）。
func absoluteURL(base, ref string) string {
	if u, err := url.Parse(ref); err == nil && u.IsAbs() {
		return ref
	}
	b, err := url.Parse(base + "/")
	if err != nil {
		return ref
	}
	u, err := b.Parse(ref)
	if err != nil {
		return ref
	}
	return u.String()
}

// consent 是用户对协议的同意记录（<状态根>/consent.json）。
type consent struct {
	AgreedAt string   `json:"agreed_at"`
	Docs     []string `json:"docs"`
}

func loadConsent() consent {
	var c consent
	dir, err := cfg.StateDir()
	if err != nil {
		return c
	}
	if b, err := os.ReadFile(filepath.Join(dir, "consent.json")); err == nil {
		_ = json.Unmarshal(b, &c)
	}
	return c
}

// covers 报告已同意的记录是否覆盖当前这几份协议（新增协议要重新同意）。
func (c consent) covers(docs []legalDoc) bool {
	agreed := map[string]bool{}
	for _, u := range c.Docs {
		agreed[u] = true
	}
	for _, d := range docs {
		if !agreed[d.URL] {
			return false
		}
	}
	return true
}

func (c consent) save() error {
	dir, err := cfg.StateDir()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	b, err := json.Marshal(c)
	if err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(dir, "consent.json"), b, 0o600)
}

func recordConsent(docs []legalDoc) error {
	c := consent{AgreedAt: time.Now().UTC().Format(time.RFC3339)}
	for _, d := range docs {
		c.Docs = append(c.Docs, d.URL)
	}
	return c.save()
}
