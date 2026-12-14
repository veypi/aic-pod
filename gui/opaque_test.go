package gui

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
)

// 桥的第二个入参必须是 JSON 字符串：曾因传数组，数字密码被 JSON.parse 成数字，展开时报 Spread 语法错。
func TestOpaqueExpr(t *testing.T) {
	args := []any{"12345678", `id"});alert(1);//`, `m"sg`}
	expr, err := opaqueExpr("loginFinish", args)
	if err != nil {
		t.Fatal(err)
	}
	const prefix = `globalThis.vbaseOpaqueBridge.call("loginFinish",`
	if !strings.HasPrefix(expr, prefix) || !strings.HasSuffix(expr, ")") {
		t.Fatalf("expr = %s", expr)
	}
	var literal string
	if err := json.Unmarshal([]byte(strings.TrimSuffix(strings.TrimPrefix(expr, prefix), ")")), &literal); err != nil {
		t.Fatalf("第二个入参不是 JSON 字符串字面量：%v（%s）", err, expr)
	}
	var got []any
	if err := json.Unmarshal([]byte(literal), &got); err != nil {
		t.Fatalf("桥解析不了：%v（%s）", err, literal)
	}
	if !reflect.DeepEqual(got, args) {
		t.Fatalf("args = %v, want %v", got, args)
	}
}
