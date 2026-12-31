package protocol

import (
	"testing"
	"time"
)

func TestNatsRelayVerifyPreservesTargetAndRoute(t *testing.T) {
	subject, _ := HostToolReqSubject("u1", "parent")
	r := NatsRequest{
		HostID: "child", RelayHostID: "parent", Subject: subject, Caller: "u1",
		Nonce: "nonce", Deadline: time.Now().Add(time.Minute).UnixMilli(),
		AuthorizationUntil: time.Now().Add(2 * time.Minute).UnixMilli(), Request: execReq(),
	}
	NatsSign("secret", &r)
	if err := NatsRelayVerify("secret", "parent", subject, r, time.Now()); err != nil {
		t.Fatal(err)
	}
	if err := NatsVerify("secret", "parent", subject, r, time.Now()); err == nil {
		t.Fatal("relay envelope accepted as a direct local execution")
	}
	r.HostID = "another-child"
	if err := NatsRelayVerify("secret", "parent", subject, r, time.Now()); err == nil {
		t.Fatal("target change was not covered by the signature")
	}
	r.HostID = "child"
	r.RelayHostID = "another-parent"
	if err := NatsRelayVerify("secret", "parent", subject, r, time.Now()); err == nil {
		t.Fatal("wrong relay parent accepted")
	}
}
