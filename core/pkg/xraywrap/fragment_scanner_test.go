package xraywrap

import (
	"bytes"
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/xtls/xray-core/proxy"

	"github.com/choriconnect/chori-core/pkg/model"
)

func buildSyntheticClientHello(sni string) []byte {
	extSNI := make([]byte, 0, 9+len(sni))
	sniLen := len(sni)
	listLen := sniLen + 3
	extLen := listLen + 2
	extSNI = append(extSNI,
		0x00, 0x00, // extension: server_name
		byte(extLen>>8), byte(extLen),
		byte(listLen>>8), byte(listLen),
		0x00, // host_name
		byte(sniLen>>8), byte(sniLen),
	)
	extSNI = append(extSNI, []byte(sni)...)

	body := make([]byte, 0, 128)
	// Handshake header: ClientHello (0x01) + dummy handshake body + SNI ext + padding
	body = append(body, 0x01, 0x00, 0x00, 0x60)
	body = append(body, bytes.Repeat([]byte{0xab}, 48)...)
	body = append(body, extSNI...)
	body = append(body, bytes.Repeat([]byte{0xcd}, 180)...)

	rec := make([]byte, 0, 5+len(body)+4)
	rec = append(rec, 0x16, 0x03, 0x01, byte(len(body)>>8), byte(len(body)))
	rec = append(rec, body...)
	rec = append(rec, 0xde, 0xad, 0xbe, 0xef) // trailing bytes after first record
	return rec
}

func reassembleTLSRecords(t *testing.T, wire []byte) (records [][]byte, payload []byte, tail []byte) {
	t.Helper()
	pos := 0
	for pos+5 <= len(wire) && wire[pos] == 0x16 {
		recLen := int(wire[pos+3])<<8 | int(wire[pos+4])
		if pos+5+recLen > len(wire) {
			t.Fatalf("truncated TLS record at offset %d: need %d, have %d", pos, 5+recLen, len(wire)-pos)
		}
		recBody := wire[pos+5 : pos+5+recLen]
		records = append(records, recBody)
		payload = append(payload, recBody...)
		pos += 5 + recLen
	}
	return records, payload, wire[pos:]
}

func TestSplitTLSClientHelloRecordValidRecordsAndModes(t *testing.T) {
	sni := "game.exmpl.test"
	pkt := buildSyntheticClientHello(sni)
	origLen := int(pkt[3])<<8 | int(pkt[4])
	origBody := pkt[5 : 5+origLen]
	origTail := pkt[5+origLen:]

	for _, mode := range []string{"sni_split", "sni_before", "record_16", "record_24", "record_48", "record_128"} {
		out := SplitTLSClientHelloRecord(pkt, mode, sni)
		records, payload, tail := reassembleTLSRecords(t, out)
		if !bytes.Equal(payload, origBody) {
			t.Fatalf("mode %s corrupted payload bytes", mode)
		}
		if !bytes.Equal(tail, origTail) {
			t.Fatalf("mode %s corrupted trailing bytes", mode)
		}
		if len(records) < 2 {
			t.Fatalf("mode %s expected >=2 records, got %d", mode, len(records))
		}
		switch mode {
		case "sni_split":
			if len(records) != 2 {
				t.Fatalf("sni_split expected 2 records, got %d", len(records))
			}
			if !bytes.HasSuffix(records[0], []byte(sni[:len(sni)/2])) || !bytes.HasPrefix(records[1], []byte(sni[len(sni)/2:])) {
				t.Fatalf("sni_split did not split inside SNI")
			}
		case "sni_before":
			if len(records) != 2 {
				t.Fatalf("sni_before expected 2 records, got %d", len(records))
			}
			if bytes.Contains(records[0], []byte(sni)) || !bytes.Contains(records[1], []byte(sni)) {
				t.Fatalf("sni_before did not isolate SNI into second record")
			}
		case "record_16":
			for i, r := range records {
				if len(r) > 16 {
					t.Fatalf("record_16 chunk %d exceeded 16 bytes: %d", i, len(r))
				}
			}
		case "record_24":
			for i, r := range records {
				if len(r) > 24 {
					t.Fatalf("record_24 chunk %d exceeded 24 bytes: %d", i, len(r))
				}
			}
		}
	}

	// Non-ClientHello traffic passes through unchanged.
	httpReq := []byte("CONNECT example.com:443 HTTP/1.1\r\n\r\n")
	if got := SplitTLSClientHelloRecord(httpReq, "sni_split", sni); !bytes.Equal(got, httpReq) {
		t.Fatalf("non-TLS traffic modified")
	}
}

func TestBuildFragmentSpecsAndRuntimeConfig(t *testing.T) {
	if len(DefaultTCPFragmentSpecs) < 8 {
		t.Fatalf("expected diverse TCP fragment specs, got %d", len(DefaultTCPFragmentSpecs))
	}
	if len(DefaultTLSFragmentSpecs) < 4 {
		t.Fatalf("expected diverse TLS fragment specs, got %d", len(DefaultTLSFragmentSpecs))
	}

	tcpMap := BuildFragmentFreedomOutboundMap("hop", &DefaultTCPFragmentSpecs[0].Fragment, 0, "")
	if tcpMap["protocol"] != "freedom" {
		t.Fatalf("expected freedom protocol, got %v", tcpMap["protocol"])
	}
	settings, ok := tcpMap["settings"].(map[string]interface{})
	if !ok || settings["fragment"] == nil {
		t.Fatalf("expected freedom TCP fragment settings, got %v", tcpMap["settings"])
	}

	tlsMap := BuildFragmentFreedomOutboundMap("hop", &DefaultTLSFragmentSpecs[0].Fragment, 0, "")
	if _, hasSettings := tlsMap["settings"]; hasSettings {
		t.Fatalf("expected TLS fragment hop freedom outbound to omit TCP fragment settings, got %v", tlsMap["settings"])
	}

	wrapped := WrapTLSRecordSplitHandler(&tlsSplitHandler{}, "sni_split", "game.exmpl.test")
	if _, ok := any(wrapped).(proxy.GetOutbound); ok {
		t.Fatal("WrapTLSRecordSplitHandler must not implement proxy.GetOutbound so Prober invokes Dispatch()")
	}
}

func TestFragmentScannerRunsTCPAndTLSModesThroughChain(t *testing.T) {
	var inflightPing, maxInflightPing atomic.Int64
	var inflightSpeed, maxInflightSpeed atomic.Int64

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/generate_204":
			cur := inflightPing.Add(1)
			for {
				prev := maxInflightPing.Load()
				if cur <= prev || maxInflightPing.CompareAndSwap(prev, cur) {
					break
				}
			}
			time.Sleep(10 * time.Millisecond)
			inflightPing.Add(-1)
			w.WriteHeader(http.StatusNoContent)
		case "/speed":
			cur := inflightSpeed.Add(1)
			for {
				prev := maxInflightSpeed.Load()
				if cur <= prev || maxInflightSpeed.CompareAndSwap(prev, cur) {
					break
				}
			}
			defer inflightSpeed.Add(-1)
			w.WriteHeader(http.StatusOK)
			chunk := make([]byte, 32*1024)
			for i := 0; i < 6; i++ {
				if _, err := w.Write(chunk); err != nil {
					return
				}
				if fl, ok := w.(http.Flusher); ok {
					fl.Flush()
				}
				time.Sleep(15 * time.Millisecond)
			}
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	proxyAddr, closeProxy := startTestHTTPConnectProxy(t, "", 0)
	defer closeProxy()
	proxyHost, proxyPort, _ := strings.Cut(proxyAddr, ":")

	scanner := NewFragmentScanner()
	done := make(chan model.ScanProgress, 1)
	err := scanner.Start(context.Background(), model.FragmentScanRequest{
		CloudflareURI:  fmt.Sprintf("http://%s:%s#CF", proxyHost, proxyPort),
		Addresses:      []string{proxyHost},
		TestURL:        srv.URL + "/generate_204",
		SpeedTestURL:   srv.URL + "/speed",
		PingWorkers:    4,
		SpeedWorkers:   1,
		PingTimeoutMs:  1500,
		SpeedTimeoutMs: 2500,
	}, ScanCallbacks{
		OnProgress: func(p model.ScanProgress) {
			if !p.Running && (p.Phase == "done" || p.Phase == "error" || p.Phase == "stopped") {
				select {
				case done <- p:
				default:
				}
			}
		},
	})
	if err != nil {
		t.Fatalf("FragmentScanner.Start failed: %v", err)
	}

	var final model.ScanProgress
	select {
	case final = <-done:
	case <-time.After(35 * time.Second):
		scanner.Stop()
		t.Fatal("timed out waiting for fragment scan")
	}

	if final.Phase != "done" {
		t.Fatalf("expected phase done, got %q (err=%s)", final.Phase, final.Error)
	}
	if maxInflightPing.Load() != 1 || maxInflightSpeed.Load() != 1 {
		t.Fatalf("expected strict sequential Fragment ping & speedtest (1 by 1), got maxPing=%d maxSpeed=%d", maxInflightPing.Load(), maxInflightSpeed.Load())
	}

	items := scanner.Items()
	var tcpCount, tlsCount int
	for _, it := range items {
		if !strings.HasPrefix(it.Label, "Fragment ") {
			t.Fatalf("expected Fragment <num> label, got %q", it.Label)
		}
		if it.Index < 100 {
			t.Fatalf("expected fragment index >= 100, got %d (%s)", it.Index, it.Label)
		}
		if it.Hop.Fragment == nil {
			t.Fatalf("expected non-nil Hop.Fragment on %s", it.Hop.ID)
		}
		if it.SpeedBytesPerSec <= 0 || it.HopDelayMs <= 0 {
			t.Fatalf("expected positive speed and delay on %s, got speed=%d delay=%d", it.Hop.ID, it.SpeedBytesPerSec, it.HopDelayMs)
		}
		switch it.Hop.Fragment.Layer {
		case "tcp":
			tcpCount++
		case "tls":
			tlsCount++
		default:
			t.Fatalf("unexpected fragment layer %q", it.Hop.Fragment.Layer)
		}
	}
	if tcpCount != len(DefaultTCPFragmentSpecs) || tlsCount != len(DefaultTLSFragmentSpecs) {
		t.Fatalf("expected %d TCP and %d TLS items, got tcp=%d tls=%d", len(DefaultTCPFragmentSpecs), len(DefaultTLSFragmentSpecs), tcpCount, tlsCount)
	}

	// Verify re-test mode preserves Fragment <num> labels and re-measures speeds.
	retestDone := make(chan model.ScanProgress, 1)
	retestSubset := items[:2]
	err = scanner.Start(context.Background(), model.FragmentScanRequest{
		Items:          retestSubset,
		TestURL:        srv.URL + "/generate_204",
		SpeedTestURL:   srv.URL + "/speed",
		PingTimeoutMs:  1500,
		SpeedTimeoutMs: 2500,
	}, ScanCallbacks{
		OnProgress: func(p model.ScanProgress) {
			if !p.Running && (p.Phase == "done" || p.Phase == "error" || p.Phase == "stopped") {
				select {
				case retestDone <- p:
				default:
				}
			}
		},
	})
	if err != nil {
		t.Fatalf("FragmentScanner retest Start failed: %v", err)
	}
	select {
	case final = <-retestDone:
	case <-time.After(15 * time.Second):
		scanner.Stop()
		t.Fatal("timed out waiting for fragment retest")
	}
	if final.Phase != "done" || len(scanner.Items()) != 2 {
		t.Fatalf("expected 2 retested fragment items, got phase=%s count=%d", final.Phase, len(scanner.Items()))
	}
}
