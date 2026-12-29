package protocol

import (
	"strings"
	"testing"
)

func TestConnectClientNameAndParseVersion(t *testing.T) {
	name := ConnectClientName("0123456789abcdef0123456789abcdef0001")
	if name != "aic/1/0123456789abcdef0123456789abcdef0001" {
		t.Fatalf("ConnectClientName = %q", name)
	}
	v, err := ParseConnectProtocolVersion(name)
	if ConnectProtocolVersion != "aic/1" {
		t.Fatalf("ConnectProtocolVersion = %q, want aic/1", ConnectProtocolVersion)
	}
	if err != nil || v != "aic/1" {
		t.Fatalf("ParseConnectProtocolVersion = %q, %v", v, err)
	}
	v11, err := ParseConnectProtocolVersion("aic/1.1/inst/sub")
	if err != nil || v11 != "aic/1.1" {
		t.Fatalf("ParseConnectProtocolVersion minor = %q, %v", v11, err)
	}
	for _, bad := range []string{"", "aic/1", "aic//x", "aic/1/", "host-aic-1", "aic/1/my device", " aic/1/x", "aic/v1/x", "aic/1..2/x", "aic/1.2//inst"} {
		if _, err := ParseConnectProtocolVersion(bad); err == nil {
			t.Fatalf("accepted invalid connect name %q", bad)
		}
	}
}

func TestProtocolVersionCompareAndFamily(t *testing.T) {
	if ToolProtocol != "aic/1" {
		t.Fatalf("ToolProtocol = %q, want aic/1", ToolProtocol)
	}
	cases := []struct {
		client, min string
		wantOK      bool
	}{
		{"aic/1", "aic/1", true},
		{"aic/1", "aic/1.1", false}, // 门禁关键契约：min=aic/1.1 时 aic/1 进不来
		{"aic/1.1", "aic/1.1", true},
		{"aic/1.2", "aic/1.1", true},
		{"aic/1.10", "aic/1.2", true},
		{"aic/1", "aic/1.0", true},
		{"aic/2.0", "aic/1.9", true},
		{"aic/1.0.1", "aic/1", true},
		{"1", "aic/1", false}, // 缺 aic/ 前缀的裸数字不是合法版本标签
		{"aic/1", "1", false}, // min 也必须是完整标签
		{"aic/1..2", "aic/1", false},
		{"aic/v1", "aic/1", false},
		{"bad", "aic/1", false},
	}
	for _, tc := range cases {
		if got := ProtocolVersionAtLeast(tc.client, tc.min); got != tc.wantOK {
			t.Fatalf("ProtocolVersionAtLeast(%q, %q) = %v, want %v", tc.client, tc.min, got, tc.wantOK)
		}
	}
	if !IsProtocolVersionLabel("aic/1") || !IsProtocolVersionLabel("aic/1.1") ||
		IsProtocolVersionLabel("1") || IsProtocolVersionLabel("aic/") || IsProtocolVersionLabel("aic/1..2") {
		t.Fatal("IsProtocolVersionLabel label validation mismatch")
	}
	msg := ProtocolVersionUpgradeError("aic/1.1", "aic/1")
	if !IsProtocolUpgradeRequired(msg) || !strings.Contains(msg, ">= aic/1.1") ||
		!strings.Contains(msg, "client is aic/1;") || strings.Contains(msg, "aic/aic/") {
		t.Fatalf("ProtocolVersionUpgradeError malformed: %q", msg)
	}
	if IsProtocolUpgradeRequired("authorization violation") {
		t.Fatal("unrelated auth error must not trigger protocol upgrade")
	}
	if got := protocolFamilyTag("aic/1.1"); got != "aic/1" {
		t.Fatalf("protocolFamilyTag(aic/1.1) = %q, want aic/1", got)
	}
}
