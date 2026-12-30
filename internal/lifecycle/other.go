//go:build !linux

package lifecycle

import (
	"fmt"
	"io"
	"os"

	"gocontainer/internal/bootstrap"
)

func MonitorMain() int { return 125 }
func Command([]string, io.Writer, io.Writer) (int, error) {
	return 125, fmt.Errorf("lifecycle requires linux/amd64")
}
func Run(string, bootstrap.Options, bool, *os.File, *os.File) (int, error) {
	return 125, fmt.Errorf("lifecycle requires linux/amd64")
}
