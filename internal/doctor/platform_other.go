//go:build !linux

package doctor

import "context"

func runPlatform(context.Context, Options, *Report) {}

// Probe rejects internal probes on non-Linux platforms.
func Probe() int { return 125 }
