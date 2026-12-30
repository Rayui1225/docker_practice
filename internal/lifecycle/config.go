// Package lifecycle manages named containers across CLI invocations.
package lifecycle

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"gocontainer/internal/bootstrap"
)

var idPattern = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_.-]{0,62}$`)

func validID(id string) bool {
	return idPattern.MatchString(id) && !strings.Contains(id, "..")
}

type config struct {
	Version  int    `json:"schemaVersion"`
	Rootfs   string `json:"rootfs"`
	Hostname string `json:"hostname"`
	Process  struct {
		Args []string `json:"args"`
		Env  []string `json:"env"`
		Cwd  string   `json:"cwd"`
	} `json:"process"`
	Network struct {
		Mode string `json:"mode"`
	} `json:"network"`
	LogLimit int64         `json:"logLimit"`
	Setup    time.Duration `json:"setupTimeoutNs"`
	Stop     time.Duration `json:"stopTimeoutNs"`
}

func decode(r io.Reader, dst any) error {
	data, err := io.ReadAll(io.LimitReader(r, 65537))
	if err != nil {
		return err
	}
	if len(data) > 65536 {
		return fmt.Errorf("JSON exceeds 64 KiB")
	}
	d := json.NewDecoder(bytes.NewReader(data))
	d.DisallowUnknownFields()
	if err := d.Decode(dst); err != nil {
		return err
	}
	if d.Decode(new(any)) != io.EOF {
		return fmt.Errorf("unexpected trailing JSON")
	}
	return nil
}

func loadConfig(path string) (config, error) {
	var c config
	f, err := os.Open(path)
	if err != nil {
		return c, err
	}
	defer f.Close()
	if err := decode(f, &c); err != nil {
		return c, err
	}
	if c.Rootfs != "" && !filepath.IsAbs(c.Rootfs) {
		c.Rootfs, err = filepath.Abs(filepath.Join(filepath.Dir(path), c.Rootfs))
		if err != nil {
			return c, err
		}
	}
	err = c.normalize()
	return c, err
}

func fromOptions(opts bootstrap.Options) config {
	c := config{Version: 1, Rootfs: opts.Rootfs, Hostname: opts.Hostname, Setup: opts.SetupTimeout, Stop: opts.StopTimeout, LogLimit: opts.LogLimit}
	c.Process.Args = opts.Args
	return c
}

func (c *config) normalize() error {
	if c.Version != 1 {
		return fmt.Errorf("expected schemaVersion 1")
	}
	if c.Hostname == "" {
		c.Hostname = "gocontainer"
	}
	if c.Network.Mode == "" {
		c.Network.Mode = "none"
	}
	if c.Network.Mode != "none" {
		return fmt.Errorf("only network mode none is supported")
	}
	if c.Setup == 0 {
		c.Setup = 5 * time.Second
	}
	if c.Stop == 0 {
		c.Stop = 3 * time.Second
	}
	if c.Stop > 24*time.Hour {
		return fmt.Errorf("stop timeout must be at most 24 hours")
	}
	if c.LogLimit == 0 {
		c.LogLimit = 1 << 20
	}
	if c.Process.Cwd == "" {
		c.Process.Cwd = "/"
	}
	if !filepath.IsAbs(c.Process.Cwd) || strings.ContainsRune(c.Process.Cwd, 0) {
		return fmt.Errorf("cwd must be absolute")
	}
	if c.Process.Env == nil {
		c.Process.Env = []string{"PATH=/usr/bin:/bin"}
	}
	keys := map[string]bool{}
	for _, entry := range c.Process.Env {
		k, _, ok := strings.Cut(entry, "=")
		if !ok || k == "" || keys[k] || strings.ContainsRune(entry, 0) {
			return fmt.Errorf("invalid or duplicate environment key")
		}
		keys[k] = true
	}
	if c.Setup < 0 || c.Setup > time.Minute {
		return fmt.Errorf("setup timeout must be positive and at most one minute")
	}
	return c.options().Validate()
}

func (c config) options() bootstrap.Options {
	return bootstrap.Options{Rootfs: c.Rootfs, Hostname: c.Hostname, Args: c.Process.Args, Env: c.Process.Env, Cwd: c.Process.Cwd, LogLimit: c.LogLimit, SetupTimeout: c.Setup, StopTimeout: c.Stop}
}
