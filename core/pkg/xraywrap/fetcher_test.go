package xraywrap

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
)

func TestFetchConfigsTextBypassesHangingSelfProxyAndUsesDirect(t *testing.T) {
	targetSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, "vless://11111111-1111-1111-1111-111111111111@198.51.100.10:443?type=ws#Hop1\n")
	}))
	defer targetSrv.Close()

	// Simulate a dead/hanging local Chori proxy that accepts TCP connections and never replies
	deadLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen dead proxy: %v", err)
	}
	defer deadLn.Close()
	var deadHits atomic.Int32
	go func() {
		for {
			c, err := deadLn.Accept()
			if err != nil {
				return
			}
			deadHits.Add(1)
			go func(conn net.Conn) {
				defer conn.Close()
				buf := make([]byte, 512)
				_, _ = conn.Read(buf)
			}(c)
		}
	}()

	body, err := fetchConfigsText(context.Background(), targetSrv.URL, "", FetchHints{
		SelfProxyURL: "http://" + deadLn.Addr().String(),
	})
	if err != nil {
		t.Fatalf("expected direct fetch to succeed despite hanging self proxy, got: %v", err)
	}
	if !strings.Contains(body, "vless://") {
		t.Fatalf("unexpected fetched body: %q", body)
	}
	if deadHits.Load() != 0 {
		t.Fatalf("expected hanging self proxy not to be used when direct succeeds, got %d hits", deadHits.Load())
	}
}

func TestFetchConfigsTextUsesSystemProxyAndFallsBackToDirectWhenProxyFails(t *testing.T) {
	targetSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, "trojan://pass@198.51.100.11:443#DirectOK\n")
	}))
	defer targetSrv.Close()

	// Working HTTP proxy
	var proxyHits atomic.Int32
	proxySrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		proxyHits.Add(1)
		resp, err := http.Get(r.RequestURI)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadGateway)
			return
		}
		defer resp.Body.Close()
		w.WriteHeader(resp.StatusCode)
		_, _ = io.Copy(w, resp.Body)
	}))
	defer proxySrv.Close()
	proxyURL, _ := url.Parse(proxySrv.URL)

	body, err := fetchConfigsText(context.Background(), targetSrv.URL, "", FetchHints{
		SystemProxyForURL: func(_ *url.URL) *url.URL { return proxyURL },
	})
	if err != nil {
		t.Fatalf("expected fetch via working system proxy to succeed, got: %v", err)
	}
	if proxyHits.Load() == 0 {
		t.Fatal("expected working system proxy to be used")
	}
	if !strings.Contains(body, "trojan://") {
		t.Fatalf("unexpected body: %q", body)
	}

	// Now point system proxy to a closed port -> should automatically fall back to direct!
	closedLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen ephemeral: %v", err)
	}
	closedAddr := closedLn.Addr().String()
	_ = closedLn.Close()
	deadProxyURL, _ := url.Parse("http://" + closedAddr)

	body, err = fetchConfigsText(context.Background(), targetSrv.URL, "", FetchHints{
		SystemProxyForURL: func(_ *url.URL) *url.URL { return deadProxyURL },
	})
	if err != nil {
		t.Fatalf("expected fallback to direct when system proxy is down, got: %v", err)
	}
	if !strings.Contains(body, "trojan://") {
		t.Fatalf("unexpected fallback body: %q", body)
	}
}

func TestFetchConfigsTextRetriesTransientErrorsAndFollowsRedirects(t *testing.T) {
	var hits atomic.Int32
	finalSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := hits.Add(1)
		if n == 1 {
			// Simulate transient server/network failure on first attempt
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		_, _ = io.WriteString(w, "vless://22222222-2222-2222-2222-222222222222@198.51.100.12:443#RetryOK\n")
	}))
	defer finalSrv.Close()

	redirectSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, finalSrv.URL+"/macros/echo?user_content_key=secret123", http.StatusFound)
	}))
	defer redirectSrv.Close()

	body, err := fetchConfigsText(context.Background(), redirectSrv.URL+"/macros/s/abc/exec", "", FetchHints{})
	if err != nil {
		t.Fatalf("expected retry after transient 502 to succeed, got: %v", err)
	}
	if !strings.Contains(body, "RetryOK") || hits.Load() < 2 {
		t.Fatalf("expected retry success, hits=%d body=%q", hits.Load(), body)
	}
}

func TestFetchConfigsTextErrorNeverIncludesURL(t *testing.T) {
	secretPath := "https://script.google.com/macros/s/AKfycbEXAMPLE/exec"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusForbidden)
	}))
	defer srv.Close()

	_, err := fetchConfigsText(context.Background(), srv.URL+"/macros/s/AKfycbxnSECRET/exec", "", FetchHints{})
	if err == nil {
		t.Fatal("expected error for HTTP 403")
	}
	if strings.Contains(err.Error(), "http://") || strings.Contains(err.Error(), "AKfycbxnSECRET") {
		t.Fatalf("error message leaked URL: %q", err.Error())
	}
	if !strings.Contains(err.Error(), "Can't fetch config list") {
		t.Fatalf("expected friendly error prefix, got: %q", err.Error())
	}

	urlErr := &url.Error{
		Op:  "Get",
		URL: secretPath,
		Err: fmt.Errorf("net/http: TLS handshake timeout"),
	}
	formatted := formatFetchError(urlErr)
	if strings.Contains(formatted, "script.google.com") || strings.Contains(formatted, "AKfycb") || strings.Contains(formatted, "https://") {
		t.Fatalf("formatFetchError leaked URL: %q", formatted)
	}
	if formatted != "Can't fetch config list (TLS handshake timed out)" {
		t.Fatalf("unexpected formatted error: %q", formatted)
	}

	embeddedErr := errors.New(`dial failed for https://script.googleusercontent.com/macros/echo?user_content_key=xyz: bad gateway`)
	formattedEmbedded := formatFetchError(embeddedErr)
	if strings.Contains(formattedEmbedded, "script.googleusercontent.com") || strings.Contains(formattedEmbedded, "https://") {
		t.Fatalf("formatFetchError leaked embedded URL: %q", formattedEmbedded)
	}
}
