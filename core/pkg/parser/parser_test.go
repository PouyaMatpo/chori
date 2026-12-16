package parser

import (
	"testing"

	"github.com/choriconnect/chori-core/pkg/model"
)

func TestParseMainConfigVMess(t *testing.T) {
	node, reason, ok := ParseURI(model.TestFastlyURI)
	if !ok {
		t.Fatalf("expected FastlyMainConfigURI to parse, failed: %s", reason)
	}
	if node.Protocol != "vmess" {
		t.Fatalf("expected vmess, got %s", node.Protocol)
	}
	if node.Address != "fastly.com" || node.Port != 80 {
		t.Fatalf("unexpected endpoint %s:%d", node.Address, node.Port)
	}
	if node.Host != "front.invalid" || node.Path != "/grt" || node.Network != "ws" {
		t.Fatalf("unexpected ws settings: net=%s host=%s path=%s", node.Network, node.Host, node.Path)
	}
	if node.Remark != "PL4 - Fastly" {
		t.Fatalf("unexpected remark %q", node.Remark)
	}
}

func TestParseMainConfigCloudflareVLESS(t *testing.T) {
	node, reason, ok := ParseURI(model.TestCloudflareURI)
	if !ok {
		t.Fatalf("expected MainConfigURI to parse, failed: %s", reason)
	}
	if node.Protocol != "vless" {
		t.Fatalf("expected vless, got %s", node.Protocol)
	}
	if node.Address != "tonami.exmpl.test" || node.Port != 2087 {
		t.Fatalf("unexpected endpoint %s:%d", node.Address, node.Port)
	}
	if node.UUID != "11111111-1111-4111-8111-111111111111" || node.Encryption != "none" {
		t.Fatalf("unexpected vless auth: uuid=%s enc=%s", node.UUID, node.Encryption)
	}
	if node.Network != "ws" || node.Path != "/api" {
		t.Fatalf("unexpected ws settings: net=%s path=%s", node.Network, node.Path)
	}
	if node.TLS != "tls" || node.SNI != "game.exmpl.test" || node.Fingerprint != "chrome" || node.ALPN != "h2,h3" {
		t.Fatalf("unexpected tls settings: tls=%s sni=%s fp=%s alpn=%s", node.TLS, node.SNI, node.Fingerprint, node.ALPN)
	}
	if node.Remark != "test-exit" {
		t.Fatalf("unexpected remark %q", node.Remark)
	}
}

func TestParseLinesAndDeduplicate(t *testing.T) {
	raw := `
# comment
vless://11111111-1111-1111-1111-111111111111@1.2.3.4:443?security=reality&sni=example.com&pbk=abc&fp=chrome&type=tcp#NodeA
vless://11111111-1111-1111-1111-111111111111@1.2.3.4:443?security=reality&sni=example.com&pbk=abc&fp=chrome&type=tcp#NodeADuplicate
trojan://secretpass@5.6.7.8:443?sni=cdn.example.com&type=ws&path=/ws#TrojanNode
ss://YWVzLTEyOC1nY206cGFzc3dvcmQ=@9.10.11.12:8388#SSNode
invalid://broken
`
	res := ParseLines(raw)
	if res.TotalLines != 5 {
		t.Fatalf("expected 5 non-comment lines, got %d", res.TotalLines)
	}
	if res.ParsedCount != 4 {
		t.Fatalf("expected 4 parsed, got %d", res.ParsedCount)
	}
	if res.UniqueCount != 3 {
		t.Fatalf("expected 3 unique after dedup, got %d", res.UniqueCount)
	}

	escNode, reason, ok := ParseURI("vless://11111111-1111-1111-1111-111111111111@1.2.3.4:443?type=ws&amp;security=tls&amp;sni=cdn.example.com#Escaped")
	if !ok {
		t.Fatalf("expected escaped URI to parse, got %s", reason)
	}
	if escNode.Network != "ws" || escNode.TLS != "tls" || escNode.SNI != "cdn.example.com" {
		t.Fatalf("expected unescaped query params, got net=%s tls=%s sni=%s", escNode.Network, escNode.TLS, escNode.SNI)
	}
}
