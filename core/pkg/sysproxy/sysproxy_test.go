package sysproxy

import "testing"

func TestParseWindowsProxyServer(t *testing.T) {
	cases := []struct {
		raw    string
		scheme string
		want   string
	}{
		{"127.0.0.1:10808", "https", "http://127.0.0.1:10808"},
		{"http://127.0.0.1:8080", "https", "http://127.0.0.1:8080"},
		{"socks5://127.0.0.1:1080", "https", "socks5://127.0.0.1:1080"},
		{"http=127.0.0.1:8080;https=127.0.0.1:8443", "https", "http://127.0.0.1:8443"},
		{"http=127.0.0.1:8080;https=127.0.0.1:8443", "http", "http://127.0.0.1:8080"},
		{"http=127.0.0.1:8080", "https", "http://127.0.0.1:8080"},
		{"socks=127.0.0.1:10808", "https", "socks5://127.0.0.1:10808"},
		{"", "https", ""},
	}
	for _, tc := range cases {
		got := parseWindowsProxyServer(tc.raw, tc.scheme)
		gotStr := ""
		if got != nil {
			gotStr = got.String()
		}
		if gotStr != tc.want {
			t.Errorf("parseWindowsProxyServer(%q, %q) = %q, want %q", tc.raw, tc.scheme, gotStr, tc.want)
		}
	}
}

func TestShouldBypassProxy(t *testing.T) {
	override := "localhost;127.*;*.internal.local;<local>"
	if !shouldBypassProxy("localhost", override) {
		t.Fatal("expected localhost bypassed")
	}
	if !shouldBypassProxy("127.0.0.1", override) {
		t.Fatal("expected 127.0.0.1 bypassed")
	}
	if !shouldBypassProxy("intranet", override) {
		t.Fatal("expected single-label host bypassed via <local>")
	}
	if !shouldBypassProxy("api.internal.local", override) {
		t.Fatal("expected wildcard suffix bypassed")
	}
	if shouldBypassProxy("script.google.com", override) {
		t.Fatal("did not expect script.google.com bypassed")
	}
}

func TestParsePACProxyResult(t *testing.T) {
	if u := parsePACProxyResult("DIRECT"); u != nil {
		t.Fatalf("expected nil for DIRECT, got %v", u)
	}
	if u := parsePACProxyResult("PROXY 127.0.0.1:8888; DIRECT"); u == nil || u.String() != "http://127.0.0.1:8888" {
		t.Fatalf("unexpected PAC proxy result: %v", u)
	}
	if u := parsePACProxyResult("SOCKS5 127.0.0.1:1080; DIRECT"); u == nil || u.String() != "socks5://127.0.0.1:1080" {
		t.Fatalf("unexpected PAC socks5 result: %v", u)
	}
}

func TestProxyServerHasPort(t *testing.T) {
	cases := []struct {
		raw  string
		port int
		want bool
	}{
		{"127.0.0.1:2020", 2020, true},
		{"localhost:2020", 2020, true},
		{"http://127.0.0.1:2020", 2020, true},
		{"[::1]:2020", 2020, true},
		{"http=127.0.0.1:2020;https=127.0.0.1:2020", 2020, true},
		{"socks=127.0.0.1:2020", 2020, true},
		{"127.0.0.1:10808", 2020, false},
		{"http=127.0.0.1:10808;https=127.0.0.1:10809", 2020, false},
		{"", 2020, false},
		{"127.0.0.1:2020", 0, false},
	}
	for _, tc := range cases {
		if got := proxyServerHasPort(tc.raw, tc.port); got != tc.want {
			t.Errorf("proxyServerHasPort(%q, %d) = %v, want %v", tc.raw, tc.port, got, tc.want)
		}
	}
}
