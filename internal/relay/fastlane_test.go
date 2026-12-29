package relay

import "testing"

func TestFastLane(t *testing.T) {
	for _, n := range []string{"desktop_ping", "orbital_wait_command", "orbital_reply", "session_stop"} {
		if !fastLane(`{"method":"tools/call","params":{"name":"` + n + `"}}`) {
			t.Fatal(n)
		}
	}
	if fastLane(`{"method":"tools/call","params":{"name":"desktop_act"}}`) {
		t.Fatal("mutating fast")
	}
}
