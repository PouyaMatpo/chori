package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"sync"
	"syscall"

	"github.com/choriconnect/chori-core/pkg/engine"
	"github.com/choriconnect/chori-core/pkg/server"
)

func main() {
	addr := flag.String("addr", "127.0.0.1:0", "listen address for local control API")
	watchStdin := flag.Bool("watch-stdin", false, "exit cleanly when stdin closes (parent GUI exited)")
	flag.Parse()

	eng := engine.New()
	var closeOnce sync.Once
	safeClose := func() {
		closeOnce.Do(func() {
			eng.Close()
		})
	}
	defer safeClose()

	srv, err := server.Start(eng, *addr)
	if err != nil {
		fmt.Fprintf(os.Stderr, "failed to start server: %v\n", err)
		os.Exit(1)
	}
	defer srv.Close()

	watchDiagTrigger(eng)

	readyPayload, _ := json.Marshal(map[string]interface{}{
		"port":  srv.Port(),
		"token": srv.Token,
		"addr":  srv.Addr,
	})
	fmt.Printf("CHORI_READY %s\n", readyPayload)
	_ = os.Stdout.Sync()

	sigCh := make(chan os.Signal, 2)
	signal.Notify(sigCh, os.Interrupt, syscall.SIGTERM)
	ctrlDone := make(chan struct{})
	registerShutdownHook(func() {
		safeClose()
		select {
		case <-ctrlDone:
		default:
			close(ctrlDone)
		}
	})

	stdinClosed := make(chan struct{})
	if *watchStdin {
		go func() {
			_, _ = io.Copy(io.Discard, os.Stdin)
			close(stdinClosed)
		}()
	}

	select {
	case <-sigCh:
	case <-stdinClosed:
	case <-ctrlDone:
	}
	dumpOnQuit(eng)
	safeClose()
}
