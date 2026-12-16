package main

import (
	"bytes"
	"testing"
)

func TestUsageErrors(t *testing.T) {
	for _, args := range [][]string{
		nil,
		{"run"},
		{"run", "--", "echo"},
		{"run", "--hostname", "bad.name", "--", "/bin/echo"},
		{"run", "--setup-timeout", "0s", "--", "/bin/echo"},
		{"run", "--stop-timeout", "0s", "--", "/bin/echo"},
		{"run", "--log-limit", "0", "--", "/bin/echo"},
		{"run", "/bin/echo"},
		{"run", "--"},
		{"doctor"},
		{"doctor", "--scope", "wrong"},
		{"doctor", "--scope", "bootstrap", "--format", "yaml"},
		{"doctor", "--scope", "bootstrap", "unexpected"},
		{"doctor", "--scope", "bootstrap", "--timeout", "0s"},
		{"doctor", "--scope", "bootstrap", "--cgroup-parent", "/somewhere"},
	} {
		var out, errOut bytes.Buffer
		if code := run(args, &out, &errOut); code != 2 || out.Len() != 0 || errOut.Len() == 0 {
			t.Errorf("%q: code=%d stdout=%q stderr=%q", args, code, out.String(), errOut.String())
		}
	}
}
