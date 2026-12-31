package protocol

import (
	"crypto/ed25519"
	"encoding/hex"
	"strings"
	"testing"
	"time"
)

// Ed25519 固定位级测试向量：seed = 00..1f，防止 JSON 字段序或签名格式回归。
func TestDirectTicketFixedVector(t *testing.T) {
	seed, err := hex.DecodeString("000102030405060708090a0b0c0d0e0f101112131415161718191a1b1c1d1e1f")
	if err != nil {
		t.Fatal(err)
	}
	priv := ed25519.NewKeyFromSeed(seed)
	pub, ok := priv.Public().(ed25519.PublicKey)
	if !ok || hex.EncodeToString(pub) != "03a107bff3ce10be1d70dd18e74bc09967e4d6309ba50d5f1ddc8664125531b8" {
		t.Fatal("public key vector changed")
	}
	const expected = "eyJkb21haW4iOiJhaWMvaG9zdC9kaXJlY3QtdGlja2V0L3YyIiwiaG9zdF9pZCI6Imhvc3RfMSIsImNhbGxlcl9ob3N0X2lkIjoid2ViXzAxMjM0NTY3ODlhYmNkZWYwMTIzNDU2Nzg5YWJjZGVmIiwidXNlcl9pZCI6Im93bmVyXzEiLCJwY19pZCI6InBjXzEiLCJmaW5nZXJwcmludCI6InNoYS0yNTYgQUI6QUI6QUI6QUI6QUI6QUI6QUI6QUI6QUI6QUI6QUI6QUI6QUI6QUI6QUI6QUI6QUI6QUI6QUI6QUI6QUI6QUI6QUI6QUI6QUI6QUI6QUI6QUI6QUI6QUI6QUI6QUIiLCJqdGkiOiJ0X3ZlY3RvciIsImlzc3VlZF9hdCI6MTgwMDAwMDAwMCwiZXhwaXJlc19hdCI6MTgwMDAwMDA2MCwibGVhc2VfdW50aWwiOjE4MDAwMDAzMDB9.6VRJ7Hpqt0rdzJr1nZga-Kga5kJEPUWAtR3EoH8K6ST3Jvp6ofgKdEEIxsJ-ujOxvxpy0SmgRWkztMrQIySQDQ"
	now := time.Unix(1800000000, 0)
	ticket := RtcTicket{HostID: "host_1", CallerHostID: "web_0123456789abcdef0123456789abcdef", UserID: "owner_1", PCID: "pc_1", Fingerprint: "sha-256 " + strings.TrimSuffix(strings.Repeat("AB:", 32), ":"), ID: "t_vector"}
	got, err := SignRtcTicket(priv, ticket, now)
	if err != nil {
		t.Fatal(err)
	}
	if got != expected {
		t.Fatalf("ticket wire vector changed:\n got %s\nwant %s", got, expected)
	}
	verified, err := VerifyRtcTicket(pub, expected, now.Add(30*time.Second))
	if err != nil {
		t.Fatal(err)
	}
	if verified.ID != ticket.ID || verified.PCID != ticket.PCID || verified.CallerHostID != ticket.CallerHostID {
		t.Fatal("vector bindings changed")
	}
	// 篡改或错公钥拒绝
	otherPriv := ed25519.NewKeyFromSeed(bytes32Repeat(7))
	if _, err := VerifyRtcTicket(otherPriv.Public().(ed25519.PublicKey), expected, now.Add(30*time.Second)); err == nil {
		t.Fatal("wrong public key accepted ticket")
	}
}

func bytes32Repeat(b byte) []byte {
	out := make([]byte, 32)
	for i := range out {
		out[i] = b
	}
	return out
}
