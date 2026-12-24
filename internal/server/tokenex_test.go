package server

import (
	"strings"
	"testing"
	"time"

	"developer-mount/internal/protocol"
)

func TestIssueAndVerifyShortLivedToken(t *testing.T) {
	s := New("127.0.0.1:0")
	s.AuthToken = "integration-test-token"
	now := time.Date(2026, 12, 24, 12, 0, 0, 0, time.UTC)
	s.Now = func() time.Time { return now }
	issued, err := s.issueToken("alice", true, now)
	if err != nil || issued.Token == "" || !issued.ReadOnly || issued.Principal != "alice" {
		t.Fatalf("issueToken = %+v err=%v", issued, err)
	}
	got, ok := s.lookupToken(issued.Token)
	if !ok || !got.ReadOnly || got.Principal != "alice" {
		t.Fatalf("lookup issued = %+v ok=%v", got, ok)
	}
	s.Now = func() time.Time { return now.Add(2 * time.Hour) }
	if _, ok := s.lookupToken(issued.Token); ok {
		t.Fatal("expired issued token still accepted")
	}
}

func TestRequireExchangedTokenRejectsBootstrap(t *testing.T) {
	s := New("127.0.0.1:0")
	s.AuthToken = "integration-test-token"
	s.RequireExchangedToken = true
	if _, ok := s.lookupToken(s.AuthToken); ok {
		t.Fatal("bootstrap token accepted while require_exchanged_token is set")
	}
	issued, err := s.issueToken("developer", false, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if got, ok := s.lookupToken(issued.Token); !ok || got.Principal != "developer" || got.ReadOnly {
		t.Fatalf("issued token = %+v ok=%v", got, ok)
	}
}

func TestJWTBearerExchange(t *testing.T) {
	s := New("127.0.0.1:0")
	s.AuthToken = "integration-test-token"
	s.SsoHMACKey = []byte("enterprise-sso-secret")
	now := time.Now()
	s.Now = func() time.Time { return now }
	jwt, err := signHS256JWT(jwtClaims{Sub: "reviewer@corp", Exp: now.Add(time.Minute).Unix(), Role: "ro"}, s.SsoHMACKey)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := s.exchangeAssertion(nil, protocol.TokenExchangeReq{GrantType: protocol.GrantJWTBearer, Assertion: jwt})
	if err != nil || !resp.ReadOnly || resp.Principal != "reviewer@corp" || !strings.HasPrefix(resp.Token, "dm1.") {
		t.Fatalf("jwt exchange = %+v err=%v", resp, err)
	}
	if _, err := s.exchangeAssertion(nil, protocol.TokenExchangeReq{GrantType: protocol.GrantJWTBearer, Assertion: jwt + "x"}); err == nil {
		t.Fatal("tampered jwt accepted")
	}
	if _, err := s.exchangeAssertion(nil, protocol.TokenExchangeReq{GrantType: protocol.GrantClientCertificate}); err == nil {
		t.Fatal("client certificate grant succeeded without TLS")
	}
}

func TestBootstrapExchangeUsesAccessTokenReadOnly(t *testing.T) {
	s := New("127.0.0.1:0")
	s.AuthToken = "integration-test-token"
	s.AccessTokens = []AccessToken{{Token: "integration-readonly-token", Principal: "reviewer", ReadOnly: true}}
	resp, err := s.exchangeAssertion(nil, protocol.TokenExchangeReq{GrantType: protocol.GrantBootstrap, Assertion: "integration-readonly-token"})
	if err != nil || !resp.ReadOnly || resp.Principal != "reviewer" {
		t.Fatalf("bootstrap exchange = %+v err=%v", resp, err)
	}
}
