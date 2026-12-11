package protocol

import (
	"encoding/json"
	"testing"
)

// caps 不承载命令目录（发现走脚本内
// `commands` + `<cmd> --help`，不再随 caps 逐项声明）。

func TestCapsFSActionsForms(t *testing.T) {
	// 字段缺省
	var c1 Caps
	mustUnmarshal(t, `{"host_id":"host_a","fs":{}}`, &c1)
	if c1.FS.Actions != nil {
		t.Errorf("absent actions = %v, want nil", *c1.FS.Actions)
	}
	// 显式 null
	var c2 Caps
	mustUnmarshal(t, `{"host_id":"host_a","fs":{"actions":null}}`, &c2)
	if c2.FS.Actions != nil {
		t.Errorf("null actions = %v, want nil", *c2.FS.Actions)
	}
	// 空数组 = 不支持 fs
	var c3 Caps
	mustUnmarshal(t, `{"host_id":"host_a","fs":{"actions":[]}}`, &c3)
	if c3.FS.Actions == nil || len(*c3.FS.Actions) != 0 {
		t.Errorf("[] actions = %v, want non-nil empty", c3.FS.Actions)
	}
	// 子集
	var c4 Caps
	mustUnmarshal(t, `{"host_id":"host_a","fs":{"actions":["read"]}}`, &c4)
	if c4.FS.Actions == nil || len(*c4.FS.Actions) != 1 || (*c4.FS.Actions)[0] != "read" {
		t.Errorf("subset actions wrong: %v", c4.FS.Actions)
	}
}

func mustUnmarshal(t *testing.T, s string, v any) {
	t.Helper()
	if err := json.Unmarshal([]byte(s), v); err != nil {
		t.Fatal(err)
	}
}
