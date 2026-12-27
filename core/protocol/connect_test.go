package protocol

import "testing"

func TestConnectClientNameAndParseVersion(t *testing.T) {
	name := ConnectClientName("0123456789abcdef0123456789abcdef0001")
	if name != "aic/1/0123456789abcdef0123456789abcdef0001" {
		t.Fatalf("ConnectClientName = %q", name)
	}
	v, err := ParseConnectProtocolVersion(name)
	if err != nil || v != ConnectProtocolVersion {
		t.Fatalf("ParseConnectProtocolVersion = %q, %v", v, err)
	}
	for _, bad := range []string{"", "aic/1", "aic//x", "aic/1/", "host-aic-1", "aic/1/my device", " aic/1/x"} {
		if _, err := ParseConnectProtocolVersion(bad); err == nil {
			t.Fatalf("accepted invalid connect name %q", bad)
		}
	}
}
