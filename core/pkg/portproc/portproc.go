package portproc

import (
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/choriconnect/chori-core/pkg/model"
)

// FindProcesses returns unique OS processes bound to the specified local TCP/UDP port.
func FindProcesses(port int) ([]model.PortProcess, error) {
	if port < 1 || port > 65535 {
		return nil, fmt.Errorf("port %d is out of range (1-65535)", port)
	}
	procs, err := findProcesses(port)
	if err != nil {
		return nil, err
	}
	for i := range procs {
		procs[i].Self = isSelfOrParent(procs[i].PID)
		procs[i].Protected = procs[i].Self || isProtectedProcess(procs[i].PID, procs[i].Name)
	}
	return procs, nil
}

// FreePort inspects processes bound to req.Port, optionally terminates non-protected
// processes, and reports whether the port is available for binding.
func FreePort(req model.PortFreeRequest, isPortFree func(port int, allowLan bool) bool) model.PortFreeResult {
	res := model.PortFreeResult{
		Port: req.Port,
	}
	if req.Port < 1 || req.Port > 65535 {
		res.Error = fmt.Sprintf("port %d is out of range (1-65535)", req.Port)
		return res
	}

	procs, err := FindProcesses(req.Port)
	if err != nil {
		res.Error = err.Error()
		if isPortFree != nil {
			res.PortFree = isPortFree(req.Port, req.AllowLan)
		}
		return res
	}
	res.Processes = procs

	if req.Kill {
		var killErrs []string
		for _, proc := range procs {
			if proc.Self || proc.Protected {
				res.Blocked = append(res.Blocked, proc)
				continue
			}
			if err := killProcess(proc.PID); err != nil {
				if isAccessDenied(err) {
					res.AccessDenied = append(res.AccessDenied, proc)
				} else {
					killErrs = append(killErrs, fmt.Sprintf("%s (PID %d): %v", proc.Name, proc.PID, err))
				}
				continue
			}
			res.Killed = append(res.Killed, proc)
		}
		if len(killErrs) > 0 {
			res.Error = strings.Join(killErrs, "; ")
		}

		// Wait briefly for the OS to release sockets after process termination.
		if isPortFree != nil && len(res.Killed) > 0 {
			deadline := time.Now().Add(2 * time.Second)
			for !isPortFree(req.Port, req.AllowLan) && time.Now().Before(deadline) {
				time.Sleep(50 * time.Millisecond)
			}
		}
	}

	if isPortFree != nil {
		res.PortFree = isPortFree(req.Port, req.AllowLan)
	}
	return res
}

// ListRunningProcesses returns unique running desktop processes sorted by name
// for per-app VPN routing selection.
func ListRunningProcesses() ([]model.RunningProcess, error) {
	return listRunningProcesses()
}

func isSelfOrParent(pid int) bool {
	if pid <= 0 {
		return false
	}
	if pid == os.Getpid() {
		return true
	}
	ppid := os.Getppid()
	return ppid > 1 && pid == ppid
}

func isProtectedProcess(pid int, name string) bool {
	if pid <= 4 {
		return true
	}
	switch strings.ToLower(strings.TrimSpace(name)) {
	case "system", "idle", "system idle process",
		"smss.exe", "csrss.exe", "wininit.exe", "services.exe",
		"lsass.exe", "winlogon.exe", "svchost.exe", "fontdrvhost.exe",
		"init", "systemd", "launchd":
		return true
	default:
		return false
	}
}
