package bootstrap

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
)

const maxFrame = 64 * 1024

type message struct {
	Version   int       `json:"version"`
	Type      string    `json:"type"`
	Rootfs    string    `json:"rootfs,omitempty"`
	Hostname  string    `json:"hostname,omitempty"`
	Args      []string  `json:"args,omitempty"`
	Env       *[]string `json:"env,omitempty"`
	Cwd       string    `json:"cwd,omitempty"`
	Stage     string    `json:"stage,omitempty"`
	Detail    string    `json:"detail,omitempty"`
	Code      int       `json:"code,omitempty"`
	Supervise bool      `json:"supervise,omitempty"`
	Signal    int       `json:"signal,omitempty"`
}

func writeMessage(w io.Writer, m message) error {
	m.Version = 1
	data, err := json.Marshal(m)
	if err != nil {
		return err
	}
	if len(data)+1 > maxFrame {
		return fmt.Errorf("protocol frame exceeds %d bytes", maxFrame)
	}
	data = append(data, '\n')
	for len(data) > 0 {
		n, err := w.Write(data)
		if err != nil {
			return err
		}
		if n == 0 {
			return io.ErrShortWrite
		}
		data = data[n:]
	}
	return nil
}

func readMessage(r *bufio.Reader) (message, error) {
	var m message
	data, err := r.ReadSlice('\n')
	if err != nil {
		if err == io.EOF && len(data) == 0 {
			return m, io.EOF
		}
		return m, fmt.Errorf("protocol truncated or oversized frame: %w", err)
	}
	if len(data) > maxFrame {
		return m, fmt.Errorf("protocol frame too large")
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&m); err != nil {
		return m, fmt.Errorf("protocol JSON: %w", err)
	}
	var extra any
	if err := decoder.Decode(&extra); err != io.EOF {
		return m, fmt.Errorf("protocol frame must contain one JSON value")
	}
	if m.Version != 1 {
		return m, fmt.Errorf("unsupported protocol version %d", m.Version)
	}
	return m, nil
}

func bareMessage(m message, kind string) bool {
	return m.Type == kind && m.Env == nil && m.Cwd == "" && !m.Supervise && m.Signal == 0 && m.Rootfs == "" && m.Hostname == "" && m.Args == nil && m.Stage == "" && m.Detail == "" && m.Code == 0
}

type stageError struct {
	stage, detail string
	code          int
}

func (e *stageError) Error() string { return e.stage + ": " + e.detail }

func messageError(m message) error {
	if m.Type != "ERROR" || m.Env != nil || m.Cwd != "" || m.Supervise || m.Signal != 0 || m.Stage == "" || m.Detail == "" || m.Rootfs != "" || m.Hostname != "" || m.Args != nil ||
		(m.Code != 125 && m.Code != 126 && m.Code != 127) || (m.Code != 125 && m.Stage != "exec") {
		return fmt.Errorf("protocol: invalid error response")
	}
	return &stageError{stage: m.Stage, detail: m.Detail, code: m.Code}
}
