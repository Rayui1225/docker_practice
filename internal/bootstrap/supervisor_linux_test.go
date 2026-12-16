package bootstrap

import (
	"syscall"
	"testing"
)

func TestSupervisorMessages(t *testing.T) {
	for _, m := range []message{
		{Type: "EXIT", Code: 7}, {Type: "EXIT", Code: 143, Signal: 15},
	} {
		if !validExitMessage(m) {
			t.Fatalf("rejected exit: %+v", m)
		}
	}
	for _, m := range []message{
		{Type: "EXIT", Code: -1}, {Type: "EXIT", Code: 256}, {Type: "EXIT", Code: 0, Signal: 15}, {Type: "EXIT", Args: []string{"ignored"}},
	} {
		if validExitMessage(m) {
			t.Fatalf("accepted exit: %+v", m)
		}
	}
	if !validSignalMessage(message{Type: "SIGNAL", Signal: int(syscall.SIGTERM)}) {
		t.Fatal("TERM rejected")
	}
	for _, m := range []message{
		{Type: "SIGNAL", Signal: 9}, {Type: "SIGNAL"}, {Type: "SIGNAL", Signal: 15, Code: 7},
	} {
		if validSignalMessage(m) {
			t.Fatalf("accepted signal: %+v", m)
		}
	}
}
