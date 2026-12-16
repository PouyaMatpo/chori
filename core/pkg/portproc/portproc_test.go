package portproc

import (
	"bufio"
	"fmt"
	"net"
	"os"
	"os/exec"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/choriconnect/chori-core/pkg/model"
)

func TestHelperPortListener(t *testing.T) {
	if os.Getenv("CHORI_TEST_PORT_HELPER") != "1" {
		return
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		fmt.Fprintf(os.Stderr, "listen failed: %v\n", err)
		os.Exit(2)
	}
	defer ln.Close()
	port := ln.Addr().(*net.TCPAddr).Port
	fmt.Printf("PORT=%d\n", port)
	_ = os.Stdout.Sync()

	for {
		time.Sleep(1 * time.Second)
	}
}

func testPortAvailable(port int, allowLan bool) bool {
	ln, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", port))
	if err != nil {
		return false
	}
	_ = ln.Close()
	if allowLan {
		ln2, err := net.Listen("tcp", fmt.Sprintf("0.0.0.0:%d", port))
		if err != nil {
			return false
		}
		_ = ln2.Close()
	}
	return true
}

func TestFindProcessesProtectsSelf(t *testing.T) {
	if runtime.GOOS != "windows" && runtime.GOOS != "linux" {
		t.Skip("port process inspection only implemented on windows and linux")
	}

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	defer ln.Close()
	port := ln.Addr().(*net.TCPAddr).Port

	res := FreePort(model.PortFreeRequest{
		Port:     port,
		AllowLan: false,
		Kill:     true,
	}, testPortAvailable)

	if len(res.Processes) == 0 {
		t.Fatalf("expected to find self process on port %d, got none (err=%q)", port, res.Error)
	}
	if len(res.Killed) != 0 {
		t.Fatalf("expected self process not to be killed, got %+v", res.Killed)
	}
	if len(res.Blocked) == 0 || !res.Blocked[0].Self || !res.Blocked[0].Protected {
		t.Fatalf("expected self process to be marked Blocked & Self, got %+v", res.Blocked)
	}
}

func TestFreePortFindsAndKillsSubprocess(t *testing.T) {
	if runtime.GOOS != "windows" && runtime.GOOS != "linux" {
		t.Skip("port process inspection only implemented on windows and linux")
	}

	cmd := exec.Command(os.Args[0], "-test.run=^TestHelperPortListener$")
	cmd.Env = append(os.Environ(), "CHORI_TEST_PORT_HELPER=1")
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatalf("stdout pipe: %v", err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatalf("start helper: %v", err)
	}
	defer func() {
		if cmd.Process != nil {
			_ = cmd.Process.Kill()
		}
		_ = cmd.Wait()
	}()

	sc := bufio.NewScanner(stdout)
	var port int
	for sc.Scan() {
		line := sc.Text()
		if strings.HasPrefix(line, "PORT=") {
			port, err = strconv.Atoi(strings.TrimPrefix(line, "PORT="))
			if err != nil {
				t.Fatalf("parse port %q: %v", line, err)
			}
			break
		}
	}
	if port <= 0 {
		t.Fatalf("helper process did not report a listening port")
	}

	if testPortAvailable(port, false) {
		t.Fatalf("expected port %d to be occupied by helper process", port)
	}

	res := FreePort(model.PortFreeRequest{
		Port:     port,
		AllowLan: false,
		Kill:     true,
	}, testPortAvailable)

	if !res.PortFree {
		t.Fatalf("expected port %d to be free after kill, got %+v", port, res)
	}
	if len(res.Killed) != 1 || res.Killed[0].PID != cmd.Process.Pid {
		t.Fatalf("expected helper PID %d to be killed, got %+v", cmd.Process.Pid, res)
	}
	if res.Killed[0].Name == "" {
		t.Fatalf("expected killed process name to be populated, got %+v", res.Killed[0])
	}
}
