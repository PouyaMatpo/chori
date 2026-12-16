//go:build android

package mobile

import (
	"encoding/json"
	"fmt"
	"sync"
	"syscall"

	"github.com/choriconnect/chori-core/pkg/engine"
	"github.com/choriconnect/chori-core/pkg/model"
	"github.com/choriconnect/chori-core/pkg/server"
	"github.com/xtls/xray-core/transport/internet"
)

// SocketProtector is implemented in Kotlin (calling VpnService.protect(fd)) and passed via gomobile.
type SocketProtector interface {
	Protect(fd int) bool
}

var (
	mu           sync.Mutex
	eng          *engine.Engine
	srv          *server.Server
	protector    SocketProtector
	ctlInstalled bool
)

// SetSocketProtector registers Android's VpnService.protect callback with Xray's system dialer.
func SetSocketProtector(p SocketProtector) error {
	mu.Lock()
	defer mu.Unlock()
	protector = p
	if !ctlInstalled {
		err := internet.RegisterDialerController(func(network, address string, c syscall.RawConn) error {
			var protectErr error
			if err := c.Control(func(fd uintptr) {
				mu.Lock()
				cb := protector
				mu.Unlock()
				if cb != nil && !cb.Protect(int(fd)) {
					protectErr = fmt.Errorf("VpnService.protect failed for fd %d", fd)
				}
			}); err != nil {
				return err
			}
			return protectErr
		})
		if err != nil {
			return err
		}
		ctlInstalled = true
	}
	return nil
}

// StartDaemon starts the in-process HTTP+SSE API for Flutter on Android and returns JSON {"port":..., "token":...}.
func StartDaemon() (string, error) {
	mu.Lock()
	defer mu.Unlock()
	if srv != nil {
		b, _ := json.Marshal(map[string]interface{}{
			"port":  srv.Port(),
			"token": srv.Token,
			"addr":  srv.Addr,
		})
		return string(b), nil
	}
	eng = engine.New()
	var err error
	srv, err = server.Start(eng, "127.0.0.1:0")
	if err != nil {
		eng.Close()
		eng = nil
		return "", err
	}
	b, _ := json.Marshal(map[string]interface{}{
		"port":  srv.Port(),
		"token": srv.Token,
		"addr":  srv.Addr,
	})
	return string(b), nil
}

// StopDaemon shuts down the tunnel and local API.
func StopDaemon() {
	mu.Lock()
	defer mu.Unlock()
	if srv != nil {
		_ = srv.Close()
		srv = nil
	}
	if eng != nil {
		eng.Close()
		eng = nil
	}
}

// ConnectWithRequestJSON starts a System Proxy or TUN (with tunFd) connection from Kotlin VpnService.
func ConnectWithRequestJSON(reqJSON string) (string, error) {
	mu.Lock()
	e := eng
	mu.Unlock()
	if e == nil {
		return "", fmt.Errorf("daemon not started")
	}
	var req model.ConnectRequest
	if err := json.Unmarshal([]byte(reqJSON), &req); err != nil {
		return "", err
	}
	st, err := e.Connect(req)
	b, _ := json.Marshal(st)
	return string(b), err
}

// Disconnect stops any active Xray tunnel.
func Disconnect() {
	mu.Lock()
	e := eng
	mu.Unlock()
	if e != nil {
		e.Disconnect()
	}
}
