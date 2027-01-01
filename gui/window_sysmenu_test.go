package gui

import (
	"strings"
	"testing"
)

func TestSCKeyMenuCommand(t *testing.T) {
	cases := []struct {
		name   string
		msg    uint32
		wParam uintptr
		want   bool
	}{
		{"Alt+Space SC_KEYMENU", wmSysCommand, scKeyMenu, true},
		{"SC_KEYMENU 低位标志不敏感", wmSysCommand, scKeyMenu | 0x0008, true},
		{"Alt 单按菜单激活也吞掉（防隐藏菜单栏浮层）", wmSysCommand, scKeyMenu | 0x0000, true},
		{"SC_CLOSE（Alt+F4）不拦", wmSysCommand, 0xF060, false},
		{"普通按键消息不拦", 0x0100, scKeyMenu, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := scKeyMenuCommand(tc.msg, tc.wParam); got != tc.want {
				t.Fatalf("scKeyMenuCommand(%#x, %#x) = %v, want %v", tc.msg, tc.wParam, got, tc.want)
			}
		})
	}
}

func TestDesktopAccelSpecs(t *testing.T) {
	specs := desktopAccelSpecs(defaultDesktopKeymap())
	// 排序后 keys = f, r, space, w
	if len(specs) != 4 {
		t.Fatalf("默认加速键数量 = %d, want 4 (%+v)", len(specs), specs)
	}
	wantAcc := []string{"Alt+F", "Alt+R", "Alt+Space", "Alt+W"}
	for i, acc := range wantAcc {
		if specs[i].Acc != acc {
			t.Fatalf("第 %d 个加速键 = %q, want %q", i, specs[i].Acc, acc)
		}
		if !specs[i].Payload.Alt || specs[i].Payload.Type != "keydown" || specs[i].Payload.Ctrl || specs[i].Payload.Shift {
			t.Fatalf("第 %d 个加速键 payload 修饰键不对: %+v", i, specs[i].Payload)
		}
	}
	if specs[2].Payload.Code != "Space" || specs[2].Payload.Key != " " {
		t.Fatalf("Space payload 不对: %+v", specs[2].Payload)
	}
	if specs[1].Payload.Code != "KeyR" || specs[1].Payload.Key != "r" {
		t.Fatalf("R payload 不对: %+v", specs[1].Payload)
	}

	// 自定义 leader + 组合（Ctrl+Shift+K、Ctrl+ArrowUp），大小写混杂的 leader 也归一化。
	custom := desktopAccelSpecs(desktopKeymap{
		Leader:   []string{"Shift", "ctrl"},
		Bindings: map[string]string{"k": "act1", "arrowup": "act2", "f12": "act3", "unknown!key": "act4"},
	})
	if len(custom) != 3 {
		t.Fatalf("自定义加速键数量 = %d, want 3 (%+v)", len(custom), custom)
	}
	if custom[0].Acc != "Ctrl+Shift+Up" || custom[0].Payload.Code != "ArrowUp" || !custom[0].Payload.Ctrl || !custom[0].Payload.Shift || custom[0].Payload.Alt {
		t.Fatalf("自定义 Ctrl+Shift+Up 不对: %+v", custom[0])
	}
	if custom[1].Acc != "Ctrl+Shift+F12" || custom[1].Payload.Code != "F12" {
		t.Fatalf("自定义 Ctrl+Shift+F12 不对: %+v", custom[1])
	}
	if custom[2].Acc != "Ctrl+Shift+K" || custom[2].Payload.Code != "KeyK" {
		t.Fatalf("自定义 Ctrl+Shift+K 不对: %+v", custom[2])
	}

	// 空 leader 不生成加速键（不会把普通键抢走）。
	if got := desktopAccelSpecs(desktopKeymap{Leader: nil, Bindings: map[string]string{"f": "x"}}); len(got) != 0 {
		t.Fatalf("空 leader 不应生成加速键: %+v", got)
	}
}

func TestBridgeForwardsNativeKey(t *testing.T) {
	if !strings.Contains(bridgeJS, `mygo.on("desktop.nativekey"`) || nativeKeyEvent.Name() != "desktop.nativekey" {
		t.Fatal("bridge.js 未订阅 desktop.nativekey 事件")
	}
	if !strings.Contains(bridgeJS, `mygo.call("Desktop.Shortcuts", "set", km)`) {
		t.Fatal("bridge.js 未向 Desktop.Shortcuts 同步 keymap")
	}
}
