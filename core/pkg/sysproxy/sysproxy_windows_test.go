//go:build windows

package sysproxy

import (
	"net/url"
	"testing"
)

type fakeWinProxyStore struct {
	state       winProxyState
	writeCount  int
	notifyCount int
	hasMarker   bool
	marker      winProxyMarker
}

func (f *fakeWinProxyStore) LoadMarker() (winProxyMarker, bool) {
	return f.marker, f.hasMarker
}

func (f *fakeWinProxyStore) SaveMarker(m winProxyMarker) {
	f.marker = m
	f.hasMarker = true
}

func (f *fakeWinProxyStore) ClearMarker() {
	f.hasMarker = false
	f.marker = winProxyMarker{}
}

func (f *fakeWinProxyStore) Read() (winProxyState, error) {
	return f.state, nil
}

func (f *fakeWinProxyStore) Write(enable uint32, server *string, bypass *string) error {
	f.writeCount++
	f.state.ProxyEnable = enable
	if server != nil {
		f.state.ProxyServer = *server
		f.state.HasServer = true
	} else {
		f.state.ProxyServer = ""
		f.state.HasServer = false
	}
	if bypass != nil {
		f.state.ProxyOverride = *bypass
		f.state.HasBypass = true
	} else {
		f.state.ProxyOverride = ""
		f.state.HasBypass = false
	}
	return nil
}

func (f *fakeWinProxyStore) Notify() {
	f.notifyCount++
}

func TestWindowsManagerClearNeverClobbersExternalProxyWhenNotSaved(t *testing.T) {
	store := &fakeWinProxyStore{
		state: winProxyState{
			ProxyEnable:   1,
			ProxyServer:   "127.0.0.1:10808",
			HasServer:     true,
			ProxyOverride: "<local>",
			HasBypass:     true,
		},
	}
	mgr := newWindowsManagerWithStore(store)

	if err := mgr.Clear(); err != nil {
		t.Fatalf("Clear failed: %v", err)
	}
	if store.writeCount != 0 || store.notifyCount != 0 {
		t.Fatalf("expected Clear without Set to be a no-op, got writes=%d notifies=%d", store.writeCount, store.notifyCount)
	}
	if store.state.ProxyEnable != 1 || store.state.ProxyServer != "127.0.0.1:10808" {
		t.Fatalf("external system proxy was clobbered: %+v", store.state)
	}
}

func TestWindowsManagerSetAndClearRespectsOwnership(t *testing.T) {
	store := &fakeWinProxyStore{
		state: winProxyState{
			ProxyEnable:   1,
			ProxyServer:   "127.0.0.1:10808",
			HasServer:     true,
			ProxyOverride: "<local>",
			HasBypass:     true,
		},
	}
	mgr := newWindowsManagerWithStore(store)
	target, _ := url.Parse("https://api.anthropic.com")

	// Set Chori proxy on :2020 -> should save v2rayN's 127.0.0.1:10808
	if err := mgr.Set(2020, 2020); err != nil {
		t.Fatalf("Set(2020) failed: %v", err)
	}
	if store.state.ProxyEnable != 1 || store.state.ProxyServer != "127.0.0.1:2020" {
		t.Fatalf("unexpected proxy state after Set: %+v", store.state)
	}
	// SystemProxyForURL ignores Chori's own override and returns pre-Chori external proxy
	if got := mgr.SystemProxyForURL(target); got == nil || got.String() != "http://127.0.0.1:10808" {
		t.Fatalf("expected pre-Chori proxy 127.0.0.1:10808, got %v", got)
	}

	// Clear restores v2rayN's 127.0.0.1:10808
	if err := mgr.Clear(); err != nil {
		t.Fatalf("Clear failed: %v", err)
	}
	if store.state.ProxyEnable != 1 || store.state.ProxyServer != "127.0.0.1:10808" || store.state.ProxyOverride != "<local>" {
		t.Fatalf("expected pre-Chori state restored, got %+v", store.state)
	}

	// Now suppose Chori Set(2020), then v2rayN overwrites ProxyServer to 127.0.0.1:10809
	store.state = winProxyState{ProxyEnable: 0}
	if err := mgr.Set(2020, 2020); err != nil {
		t.Fatalf("Set(2020) failed: %v", err)
	}
	store.state.ProxyEnable = 1
	store.state.ProxyServer = "127.0.0.1:10809"
	store.state.HasServer = true
	writesBefore := store.writeCount
	notifiesBefore := store.notifyCount

	// SystemProxyForURL should reflect live external takeover
	if got := mgr.SystemProxyForURL(target); got == nil || got.String() != "http://127.0.0.1:10809" {
		t.Fatalf("expected live external proxy 127.0.0.1:10809, got %v", got)
	}

	// Clear must NOT overwrite v2rayN's 127.0.0.1:10809 with stale prevEnable=0
	if err := mgr.Clear(); err != nil {
		t.Fatalf("Clear after external takeover failed: %v", err)
	}
	if store.writeCount != writesBefore || store.notifyCount != notifiesBefore {
		t.Fatalf("expected Clear to skip write/notify after external takeover")
	}
	if store.state.ProxyEnable != 1 || store.state.ProxyServer != "127.0.0.1:10809" {
		t.Fatalf("external proxy was overwritten by stale Clear: %+v", store.state)
	}

	// Re-taking via Set(2021) after external takeover must capture 127.0.0.1:10809 as prev
	if err := mgr.Set(2020, 2020); err != nil {
		t.Fatalf("Set(2020) failed: %v", err)
	}
	store.state.ProxyServer = "127.0.0.1:10809"
	if err := mgr.Set(2021, 2021); err != nil {
		t.Fatalf("Set(2021) failed: %v", err)
	}
	if err := mgr.Clear(); err != nil {
		t.Fatalf("Clear after re-Set failed: %v", err)
	}
	if store.state.ProxyEnable != 1 || store.state.ProxyServer != "127.0.0.1:10809" {
		t.Fatalf("expected Clear to restore 127.0.0.1:10809, got %+v", store.state)
	}
}

func TestWindowsManagerReconcileStartupClearsOrphanAndPreservesPriorProxy(t *testing.T) {
	// Simulate crash while Chori had set 127.0.0.1:2020 over pre-existing disabled proxy
	store := &fakeWinProxyStore{
		state: winProxyState{
			ProxyEnable:   1,
			ProxyServer:   "127.0.0.1:2020",
			HasServer:     true,
			ProxyOverride: defaultBypass,
			HasBypass:     true,
		},
		hasMarker: true,
		marker: winProxyMarker{
			SetServer:  "127.0.0.1:2020",
			PrevEnable: 0,
		},
	}

	// Case 1: Reopening in local_proxy (not expecting system proxy) clears the orphan
	mgr := newWindowsManagerWithStore(store)
	if err := mgr.ReconcileStartup(false, 2020); err != nil {
		t.Fatalf("ReconcileStartup(false) failed: %v", err)
	}
	if store.state.ProxyEnable != 0 || store.hasMarker {
		t.Fatalf("expected orphan system proxy and marker cleared, got state=%+v hasMarker=%v", store.state, store.hasMarker)
	}

	// Case 2: Reopening in system_proxy re-applies Chori system proxy
	store.state = winProxyState{ProxyEnable: 0}
	mgr2 := newWindowsManagerWithStore(store)
	if err := mgr2.ReconcileStartup(true, 2020); err != nil {
		t.Fatalf("ReconcileStartup(true) failed: %v", err)
	}
	if store.state.ProxyEnable != 1 || store.state.ProxyServer != "127.0.0.1:2020" || !store.hasMarker {
		t.Fatalf("expected system proxy re-applied with marker, got state=%+v hasMarker=%v", store.state, store.hasMarker)
	}
}

func TestWindowsManagerReconcileRemovesAnyMatchingPortProxyAndLeavesOtherPorts(t *testing.T) {
	// Even without a marker and with custom/no bypass or protocol-mapped proxy,
	// any enabled proxy matching Chori's current port is recognized and removed.
	for _, tc := range []winProxyState{
		{ProxyEnable: 1, ProxyServer: "127.0.0.1:2020", HasServer: true},
		{ProxyEnable: 1, ProxyServer: "localhost:2020", HasServer: true, ProxyOverride: "<local>", HasBypass: true},
		{ProxyEnable: 1, ProxyServer: "http=127.0.0.1:2020;https=127.0.0.1:2020", HasServer: true},
	} {
		store := &fakeWinProxyStore{state: tc}
		mgr := newWindowsManagerWithStore(store)
		if err := mgr.ReconcileStartup(false, 2020); err != nil {
			t.Fatalf("ReconcileStartup(false) for %+v failed: %v", tc, err)
		}
		if store.state.ProxyEnable != 0 || store.state.HasServer {
			t.Fatalf("expected matching-port proxy %+v to be removed, got %+v", tc, store.state)
		}
		if store.notifyCount != 1 {
			t.Fatalf("expected Notify once for %+v, got %d", tc, store.notifyCount)
		}
	}

	// External proxy on a different port must never be removed.
	extStore := &fakeWinProxyStore{
		state: winProxyState{
			ProxyEnable:   1,
			ProxyServer:   "127.0.0.1:10808",
			HasServer:     true,
			ProxyOverride: "<local>",
			HasBypass:     true,
		},
	}
	extMgr := newWindowsManagerWithStore(extStore)
	if err := extMgr.ReconcileStartup(false, 2020); err != nil {
		t.Fatalf("ReconcileStartup(false) failed: %v", err)
	}
	if extStore.state.ProxyEnable != 1 || extStore.state.ProxyServer != "127.0.0.1:10808" || extStore.writeCount != 0 {
		t.Fatalf("expected external proxy on different port untouched, got %+v writes=%d", extStore.state, extStore.writeCount)
	}

	// Setting over a stale Chori proxy on the same port must not save it as pre-Chori state.
	staleStore := &fakeWinProxyStore{
		state: winProxyState{
			ProxyEnable: 1,
			ProxyServer: "127.0.0.1:2020",
			HasServer:   true,
		},
	}
	staleMgr := newWindowsManagerWithStore(staleStore)
	if err := staleMgr.Set(2020, 2020); err != nil {
		t.Fatalf("Set(2020) failed: %v", err)
	}
	if err := staleMgr.Clear(); err != nil {
		t.Fatalf("Clear() failed: %v", err)
	}
	if staleStore.state.ProxyEnable != 0 {
		t.Fatalf("expected Clear() after Set over same-port stale proxy to disable proxy, got %+v", staleStore.state)
	}
}
