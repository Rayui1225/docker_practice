//go:build !linux

package bootstrap

import (
	"context"
	"fmt"
	"os"
	"runtime"
)

func runPlatform(context.Context, Options, *os.File, *os.File) (Result, error) {
	return Result{ExitCode: 125}, fmt.Errorf("run requires linux/amd64; got %s/%s", runtime.GOOS, runtime.GOARCH)
}

// Child rejects bootstrap entry on unsupported platforms.
func Child() int { return 125 }
