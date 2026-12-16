//go:build !windows && !linux

package portproc

import (
	"fmt"

	"github.com/choriconnect/chori-core/pkg/model"
)

func findProcesses(port int) ([]model.PortProcess, error) {
	return nil, nil
}

func killProcess(pid int) error {
	return fmt.Errorf("terminating port processes is not supported on this platform")
}

func isAccessDenied(err error) bool {
	return false
}

func listRunningProcesses() ([]model.RunningProcess, error) {
	return nil, nil
}
