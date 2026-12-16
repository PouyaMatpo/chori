//go:build windows || (linux && !android)

package main

/*
#include <stdlib.h>
*/
import "C"
import (
	"encoding/json"
	"sync"
	"unsafe"

	"github.com/choriconnect/chori-core/pkg/engine"
	"github.com/choriconnect/chori-core/pkg/server"
)

var (
	ffiMu  sync.Mutex
	ffiEng *engine.Engine
	ffiSrv *server.Server
)

//export ChoriStartCore
func ChoriStartCore() *C.char {
	ffiMu.Lock()
	defer ffiMu.Unlock()

	if ffiSrv != nil {
		b, _ := json.Marshal(map[string]interface{}{
			"port":  ffiSrv.Port(),
			"token": ffiSrv.Token,
			"addr":  ffiSrv.Addr,
		})
		return C.CString(string(b))
	}

	eng := engine.New()
	srv, err := server.Start(eng, "127.0.0.1:0")
	if err != nil {
		eng.Close()
		b, _ := json.Marshal(map[string]interface{}{"error": err.Error()})
		return C.CString(string(b))
	}

	ffiEng = eng
	ffiSrv = srv
	b, _ := json.Marshal(map[string]interface{}{
		"port":  srv.Port(),
		"token": srv.Token,
		"addr":  srv.Addr,
	})
	return C.CString(string(b))
}

//export ChoriStopCore
func ChoriStopCore() {
	ffiMu.Lock()
	defer ffiMu.Unlock()

	if ffiSrv != nil {
		_ = ffiSrv.Close()
		ffiSrv = nil
	}
	if ffiEng != nil {
		ffiEng.Close()
		ffiEng = nil
	}
}

//export ChoriFreeString
func ChoriFreeString(p *C.char) {
	if p != nil {
		C.free(unsafe.Pointer(p))
	}
}

func main() {}
