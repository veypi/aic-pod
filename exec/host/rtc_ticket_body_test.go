package host

import "testing"

func TestDirectTicketBodyOmitsEmptyOptionalFields(t *testing.T) {
	open := directTicketBody("pc_1", "sha-256 AA", "", "", "", "host_caller")
	if _, ok := open["connection_id"]; ok {
		t.Fatalf("open ticket body must omit connection_id: %v", open)
	}
	if _, ok := open["session_id"]; ok {
		t.Fatalf("empty session must be omitted: %v", open)
	}
	renew := directTicketBody("pc_1", "sha-256 AA", "conn_1", "sess_1", "agent_1", "host_caller")
	if renew["connection_id"] != "conn_1" || renew["session_id"] != "sess_1" || renew["agent_id"] != "agent_1" {
		t.Fatalf("renew body = %v", renew)
	}
}
