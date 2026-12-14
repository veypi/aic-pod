// Package clientbridge 是三端共用的客户端资产：文案（l10n.json）等。
package clientbridge

import (
	_ "embed"
	"encoding/json"
)

//go:embed l10n.json
var l10nJSON []byte

// texts 是 语言 → 扁平键（"login.submit"）→ 文案。
var texts = func() map[string]map[string]string {
	var m map[string]map[string]string
	if err := json.Unmarshal(l10nJSON, &m); err != nil {
		panic("clientbridge: l10n.json 解析失败：" + err.Error())
	}
	return m
}()

// T 取文案；语言或键缺失时回落到 zh-CN，再缺就返回键本身（空白比键更糟）。
func T(lang, key string) string {
	if v := texts[lang][key]; v != "" {
		return v
	}
	if v := texts["zh-CN"][key]; v != "" {
		return v
	}
	return key
}
