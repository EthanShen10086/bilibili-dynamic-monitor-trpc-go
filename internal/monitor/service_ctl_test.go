package monitor

import "testing"

func TestParseLaunchctlPID(t *testing.T) {
	pid, err := ParseLaunchctlPID("state = running\n\tpid = 4242\n")
	if err != nil || pid != 4242 {
		t.Fatalf("pid=%d err=%v", pid, err)
	}
	if _, err := ParseLaunchctlPID("no pid here"); err != nil {
		t.Fatal(err)
	}
}
