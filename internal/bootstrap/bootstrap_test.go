package bootstrap

import (
	"bufio"
	"bytes"
	"io"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestOptions(t *testing.T) {
	valid := Options{Rootfs: t.TempDir(), Hostname: "m1-demo", Args: []string{filepath.Join(t.TempDir(), "echo"), "hello"}, SetupTimeout: time.Second}
	if err := valid.Validate(); err != nil {
		t.Fatal(err)
	}
	for _, configure := range []func(*Options){
		func(o *Options) { o.StopTimeout = -time.Second },
		func(o *Options) { o.LogLimit = -1 },
		func(o *Options) { o.LogLimit = (64 << 20) + 1 },
	} {
		o := valid
		configure(&o)
		if err := o.Validate(); err == nil {
			t.Fatal("accepted invalid supervision limits")
		}
	}
	for _, name := range []string{"", "-demo", "demo-", "a.b", "hello world", "容器", strings.Repeat("a", 64)} {
		o := valid
		o.Hostname = name
		if err := o.Validate(); err == nil {
			t.Errorf("accepted invalid hostname %q", name)
		}
	}
	for _, args := range [][]string{nil, {"echo"}, {"/bin/echo", "bad\x00arg"}} {
		o := valid
		o.Args = args
		if err := o.Validate(); err == nil {
			t.Errorf("accepted invalid args %q", args)
		}
	}
	valid.SetupTimeout = 0
	if err := valid.Validate(); err == nil {
		t.Fatal("accepted nonpositive timeout")
	}
}

func TestProtocolRejectsMalformedFrames(t *testing.T) {
	for _, frame := range []string{
		`{"version":2,"type":"READY"}` + "\n",
		`{"version":1,"type":"READY","unknown":true}` + "\n",
		`{"version":1,"type":"READY"}`, // truncated
		`{"version":1,"type":"READY"} {}` + "\n",
		strings.Repeat("x", maxFrame+1) + "\n",
	} {
		if _, err := readMessage(bufio.NewReaderSize(strings.NewReader(frame), maxFrame)); err == nil {
			t.Errorf("accepted invalid frame of size %d", len(frame))
		}
	}
	if _, err := readMessage(bufio.NewReader(strings.NewReader(""))); err != io.EOF {
		t.Fatalf("clean EOF: %v", err)
	}
	var buf bytes.Buffer
	if err := writeMessage(&buf, message{Type: "READY"}); err != nil {
		t.Fatal(err)
	}
	m, err := readMessage(bufio.NewReaderSize(&buf, maxFrame))
	if err != nil || !bareMessage(m, "READY") {
		t.Fatalf("valid frame rejected: %+v %v", m, err)
	}
	if err := writeMessage(io.Discard, message{Type: "CONFIG", Args: []string{strings.Repeat("a", maxFrame)}}); err == nil {
		t.Fatal("oversized config accepted")
	}
}
