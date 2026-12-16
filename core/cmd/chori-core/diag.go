package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime/pprof"
	"sort"
	"time"

	"github.com/choriconnect/chori-core/pkg/engine"
)

// watchDiagTrigger writes a goroutine dump, engine status and recent Xray logs
// to <diagDir>/dump-<pid>-<time>.txt whenever <diagDir>/dump-now appears, then
// deletes the trigger. It opens no listener, so it exposes nothing new.
func watchDiagTrigger(eng *engine.Engine) {
	dir := diagDir()
	if dir == "" {
		return
	}
	trigger := filepath.Join(dir, "dump-now")
	reconnect := filepath.Join(dir, "reconnect-now")
	go func() {
		t := time.NewTicker(500 * time.Millisecond)
		defer t.Stop()
		for range t.C {
			if _, err := os.Stat(trigger); err == nil {
				_ = os.Remove(trigger)
				writeDiagDump(eng, dir, "dump")
			}
			if _, err := os.Stat(reconnect); err == nil {
				_ = os.Remove(reconnect)
				diagReconnect(eng, dir)
			}
		}
	}()
}

// diagReconnect does what the app's Disconnect/Connect buttons do, inside the
// same process, so a stall can be tested against an in-process reconnect.
func diagReconnect(eng *engine.Engine, dir string) {
	writeDiagDump(eng, dir, "prereconnect")
	started := time.Now()
	st, err := eng.ReconnectLast()
	name := fmt.Sprintf("reconnect-%d-%s.txt", os.Getpid(), started.Format("20060102-150405"))
	f, ferr := os.Create(filepath.Join(dir, name))
	if ferr != nil {
		return
	}
	defer f.Close()
	fmt.Fprintf(f, "took=%s err=%v\n", time.Since(started).Round(time.Millisecond), err)
	b, _ := json.MarshalIndent(st, "", "  ")
	f.Write(b)
}

// dumpOnQuit records the engine's state right before shutdown, so a stall the
// user "fixes" by quitting still leaves evidence behind.
func dumpOnQuit(eng *engine.Engine) {
	if dir := diagDir(); dir != "" {
		writeDiagDump(eng, dir, "quit")
	}
}

func diagDir() string {
	base, err := os.UserCacheDir()
	if err != nil {
		return ""
	}
	return filepath.Join(base, "chori", "diag")
}

const maxDiagDumps = 8

func pruneDiagDumps(dir string) {
	matches, _ := filepath.Glob(filepath.Join(dir, "*-[0-9]*-[0-9]*.txt"))
	if len(matches) <= maxDiagDumps {
		return
	}
	sort.Slice(matches, func(i, j int) bool {
		a, _ := os.Stat(matches[i])
		b, _ := os.Stat(matches[j])
		return a != nil && b != nil && a.ModTime().Before(b.ModTime())
	})
	for _, m := range matches[:len(matches)-maxDiagDumps] {
		_ = os.Remove(m)
	}
}

func writeDiagDump(eng *engine.Engine, dir, kind string) {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return
	}
	defer pruneDiagDumps(dir)
	name := fmt.Sprintf("%s-%d-%s.txt", kind, os.Getpid(), time.Now().Format("20060102-150405"))
	f, err := os.Create(filepath.Join(dir, name))
	if err != nil {
		return
	}
	defer f.Close()

	// Status takes the engine lock; a stuck lock is itself a finding, so time
	// out instead of blocking the goroutine dump.
	header := make(chan string, 1)
	go func() {
		st, _ := json.MarshalIndent(eng.Status(), "", "  ")
		logs, _ := json.MarshalIndent(eng.RecentLogs(), "", "  ")
		header <- fmt.Sprintf("== status ==\n%s\n\n== recent xray logs ==\n%s\n\n", st, logs)
	}()
	select {
	case h := <-header:
		fmt.Fprint(f, h)
	case <-time.After(3 * time.Second):
		fmt.Fprint(f, "== status ==\nTIMED OUT after 3s (engine lock held)\n\n")
	}

	fmt.Fprintf(f, "== goroutines ==\n")
	_ = pprof.Lookup("goroutine").WriteTo(f, 2)
}
