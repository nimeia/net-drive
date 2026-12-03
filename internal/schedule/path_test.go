package schedule

import "testing"

func TestChoosePathPunchSelectsPeerAndFailureSelectsRelay(t *testing.T) {
	punched := ChoosePath(Observation{PunchOK: true})
	if punched.Via != "peer" || punched.Kind != "udp" {
		t.Fatalf("completed punch choice = %+v, want peer udp", punched)
	}

	failed := ChoosePath(Observation{})
	if failed.Via != "relay" || failed.Kind != "relay" {
		t.Fatalf("failed punch choice = %+v, want relay", failed)
	}

	routable := ChoosePath(Observation{Routable: []string{"127.0.0.1:9"}, PunchOK: true})
	if routable.Via != "peer" || routable.Kind != "tcp" || routable.Addr != "127.0.0.1:9" {
		t.Fatalf("routable candidate choice = %+v, want tcp peer", routable)
	}
}
