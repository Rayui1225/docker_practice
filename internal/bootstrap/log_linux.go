package bootstrap

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"syscall"
)

const truncationMarker = "\n[gocontainer: output truncated]\n"

type streamLog struct {
	data      []byte
	truncated bool
	dropped   bool
	err       error
}

// drainStream always consumes the pipe, even after its bounded prefix fills or
// the foreground sink stops accepting data. No workload write depends on a user
// reading stdout. Opening a pipe via proc gives an independent O_NONBLOCK flag.
func drainStream(source *os.File, sink *os.File, limit int64, path string, live *os.File) streamLog {
	defer source.Close()
	var log streamLog
	fd := -1
	raw, rawErr := sink.SyscallConn()
	if rawErr == nil {
		rawErr = raw.Control(func(value uintptr) { fd = int(value) })
	}
	info, err := sink.Stat()
	if err != nil || rawErr != nil {
		log.err = errors.Join(err, rawErr)
		fd = -1
	} else if !info.Mode().IsRegular() {
		fd, err = syscall.Open(fmt.Sprintf("/proc/self/fd/%d", fd), syscall.O_WRONLY|syscall.O_NONBLOCK|syscall.O_CLOEXEC, 0)
		if err != nil {
			// The bounded log remains authoritative if attach cannot be opened.
			fd = -1
			log.dropped = true
		} else {
			defer syscall.Close(fd)
		}
	}
	forward := func(data []byte) {
		for fd >= 0 && len(data) > 0 {
			n, err := syscall.Write(fd, data)
			if err == syscall.EINTR {
				continue
			}
			if err != nil || n == 0 {
				log.dropped = true
				fd = -1 // A slow/broken reader must not block the payload or reaper.
				return
			}
			data = data[n:]
		}
	}
	buffer := make([]byte, 32*1024)
	record := func(data []byte) {
		if live != nil && log.err == nil && len(data) > 0 {
			_, log.err = live.Write(data)
		}
		forward(data)
	}
	for {
		n, readErr := source.Read(buffer)
		if n > 0 {
			keep := min(int64(n), limit-int64(len(log.data)))
			log.data = append(log.data, buffer[:keep]...)
			record(buffer[:keep])
			if keep < int64(n) {
				log.truncated = true
			}
		}
		if readErr != nil {
			if readErr != io.EOF {
				log.err = readErr
			}
			break
		}
	}
	if log.truncated {
		log.data = append(log.data, truncationMarker...)
		record([]byte(truncationMarker))
	}
	if path != "" {
		file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
		if err == nil {
			_, writeErr := file.Write(log.data)
			err = errors.Join(writeErr, file.Close())
		}
		if err != nil {
			log.err = fmt.Errorf("save bounded log %s: %w", filepath.Base(path), err)
		}
	}
	return log
}
