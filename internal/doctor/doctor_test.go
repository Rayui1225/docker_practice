package doctor

import (
	"context"
	"encoding/json"
	"path/filepath"
	"runtime"
	"testing"
	"time"
)

func TestOptions(t *testing.T) {
	valid := Options{Scope: "bootstrap", ProbeTimeout: time.Second, Timeout: time.Second}
	if err := valid.Validate(); err != nil {
		t.Fatal(err)
	}
	for _, change := range []func(*Options){
		func(o *Options) { o.Scope = "unknown" },
		func(o *Options) { o.Parent = "unexpected" },
		func(o *Options) { o.Timeout = 0 },
		func(o *Options) { o.ProbeTimeout = -time.Second },
		func(o *Options) { o.Scope = "core" },
		func(o *Options) { o.Scope = "core"; o.Parent = "relative/path" },
		func(o *Options) { o.Scope = "core"; o.Parent = string(filepath.Separator) },
	} {
		o := valid
		change(&o)
		if o.Validate() == nil {
			t.Errorf("invalid options accepted: %+v", o)
		}
	}
}

func TestReportFailuresStayFailed(t *testing.T) {
	r := Report{SchemaVersion: 1, Passed: true}
	r.add("first", context.DeadlineExceeded, "")
	r.add("second", nil, "ok")
	r.info("scope", "not covered")
	if r.Passed {
		t.Fatal("later success erased earlier failure")
	}
	b, err := json.Marshal(r)
	if err != nil {
		t.Fatal(err)
	}
	var decoded Report
	if err := json.Unmarshal(b, &decoded); err != nil || decoded.SchemaVersion != 1 || decoded.Checks[0].Status != "fail" {
		t.Fatalf("JSON contract: %s; %v", b, err)
	}
}

func TestUnsupportedPlatform(t *testing.T) {
	if runtime.GOOS == "linux" && runtime.GOARCH == "amd64" {
		return // This branch is exercised by the Windows test binary too.
	}
	r := Run(context.Background(), Options{Scope: "bootstrap", Timeout: time.Second, ProbeTimeout: time.Second})
	if r.Passed || len(r.Checks) != 1 || r.Checks[0].Name != "platform" {
		t.Fatalf("unsupported platform accepted: %+v", r)
	}
}
