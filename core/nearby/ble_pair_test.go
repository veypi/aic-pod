//go:build aic_desktop && (darwin || windows || linux)

package nearby

import (
	"errors"
	"testing"

	"tinygo.org/x/bluetooth"
)

func TestBLEAuthSecurityErrorDetection(t *testing.T) {
	cases := []struct {
		name string
		err  error
		want bool
	}{
		{"nil", nil, false},
		{"winrt insufficient authentication", errors.New("async operation failed with status 3: Bluetooth ATT error (code 0x0005)"), true},
		{"winrt insufficient encryption", errors.New("async operation failed with status 3: Bluetooth ATT error (code 0x000f)"), true},
		{"typed att 0x05", bluetooth.AttributeProtocolError(0x05), true},
		{"typed att 0x0F", bluetooth.AttributeProtocolError(0x0F), true},
		{"unrelated att invalid handle", errors.New("async operation failed with status 3: Bluetooth ATT error (code 0x0002)"), false},
		{"timeout is not pairing error", errors.New("timeout on Write()"), false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := isBLEAuthSecurityError(tc.err); got != tc.want {
				t.Fatalf("isBLEAuthSecurityError(%v) = %v, want %v", tc.err, got, tc.want)
			}
		})
	}
}

func TestPairingResultStatusDecisions(t *testing.T) {
	if !pairStatusOK(0) || !pairStatusOK(3) || pairStatusOK(2) || pairStatusOK(19) {
		t.Fatal("pairStatusOK must accept only Paired(0) and AlreadyPaired(3)")
	}
	if !unpairStatusOK(0) || !unpairStatusOK(1) || unpairStatusOK(3) {
		t.Fatal("unpairStatusOK must accept only Unpaired(0) and AlreadyUnpaired(1)")
	}
	// 全部官方枚举值都应有可读名称，未知值显式回落 Unknown。
	for status := int32(0); status <= 19; status++ {
		if got := pairStatusLabel(status); got == "" || got == "Unknown" {
			t.Fatalf("pairStatusLabel(%d) = %q", status, got)
		}
	}
	if got := pairStatusLabel(99); got != "Unknown" {
		t.Fatalf("unknown status label = %q, want Unknown", got)
	}
}
