package server

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"crypto/tls"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net"
	"strings"
	"time"
	"unicode"

	"developer-mount/internal/protocol"
)

const (
	issuedTokenPrefix = "dm1."
	defaultTokenTTL   = time.Hour
	maxTokenTTL       = 24 * time.Hour
)

type issuedClaims struct {
	Principal string `json:"p"`
	ReadOnly  bool   `json:"ro"`
	Expires   int64  `json:"exp"`
	Nonce     string `json:"n"`
}

type jwtHeader struct {
	Alg string `json:"alg"`
	Typ string `json:"typ"`
}

type jwtClaims struct {
	Sub      string `json:"sub"`
	Exp      int64  `json:"exp"`
	ReadOnly bool   `json:"read_only"`
	Role     string `json:"role,omitempty"`
}

func (s *Server) tokenTTL() time.Duration {
	if s.TokenTTL > 0 {
		return s.TokenTTL
	}
	return defaultTokenTTL
}

func (s *Server) tokenKey() []byte {
	if len(s.TokenHMACKey) > 0 {
		return s.TokenHMACKey
	}
	sum := sha256.Sum256([]byte("devmount-token-v1|" + s.AuthToken))
	return sum[:]
}

func (s *Server) issueToken(principal string, readOnly bool, now time.Time) (protocol.TokenExchangeResp, error) {
	principal = sanitizePrincipal(principal)
	if principal == "" {
		principal = "developer"
	}
	nonce := make([]byte, 8)
	if _, err := rand.Read(nonce); err != nil {
		return protocol.TokenExchangeResp{}, err
	}
	exp := now.Add(s.tokenTTL())
	claims := issuedClaims{Principal: principal, ReadOnly: readOnly, Expires: exp.Unix(), Nonce: hex.EncodeToString(nonce)}
	payload, err := json.Marshal(claims)
	if err != nil {
		return protocol.TokenExchangeResp{}, err
	}
	body := base64.RawURLEncoding.EncodeToString(payload)
	mac := hmac.New(sha256.New, s.tokenKey())
	_, _ = mac.Write([]byte(body))
	token := issuedTokenPrefix + body + "." + base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
	return protocol.TokenExchangeResp{
		Token:     token,
		ExpiresAt: protocol.NowRFC3339(exp),
		Principal: principal,
		ReadOnly:  readOnly,
	}, nil
}

func (s *Server) verifyIssuedToken(token string) (AccessToken, bool) {
	body, ok := strings.CutPrefix(token, issuedTokenPrefix)
	if !ok {
		return AccessToken{}, false
	}
	payloadB64, sigB64, ok := strings.Cut(body, ".")
	if !ok || payloadB64 == "" || sigB64 == "" {
		return AccessToken{}, false
	}
	sig, err := base64.RawURLEncoding.DecodeString(sigB64)
	if err != nil {
		return AccessToken{}, false
	}
	mac := hmac.New(sha256.New, s.tokenKey())
	_, _ = mac.Write([]byte(payloadB64))
	if subtle.ConstantTimeCompare(mac.Sum(nil), sig) != 1 {
		return AccessToken{}, false
	}
	payload, err := base64.RawURLEncoding.DecodeString(payloadB64)
	if err != nil {
		return AccessToken{}, false
	}
	var claims issuedClaims
	if err := json.Unmarshal(payload, &claims); err != nil {
		return AccessToken{}, false
	}
	now := s.Now()
	if claims.Expires <= now.Unix() {
		return AccessToken{}, false
	}
	principal := sanitizePrincipal(claims.Principal)
	if principal == "" {
		principal = "developer"
	}
	return AccessToken{Token: token, Principal: principal, ReadOnly: claims.ReadOnly}, true
}

func (s *Server) exchangeAssertion(conn net.Conn, req protocol.TokenExchangeReq) (protocol.TokenExchangeResp, error) {
	now := s.Now()
	switch req.GrantType {
	case protocol.GrantBootstrap, "":
		granted, ok := s.lookupBootstrapToken(req.Assertion)
		if !ok {
			return protocol.TokenExchangeResp{}, fmt.Errorf("bootstrap token rejected")
		}
		return s.issueToken(granted.Principal, granted.ReadOnly, now)
	case protocol.GrantJWTBearer:
		if len(s.SsoHMACKey) == 0 {
			return protocol.TokenExchangeResp{}, fmt.Errorf("jwt-bearer is not configured")
		}
		claims, err := verifyHS256JWT(req.Assertion, s.SsoHMACKey, now)
		if err != nil {
			return protocol.TokenExchangeResp{}, err
		}
		readOnly := claims.ReadOnly || strings.EqualFold(claims.Role, "ro") || strings.EqualFold(claims.Role, "readonly")
		return s.issueToken(claims.Sub, readOnly, now)
	case protocol.GrantClientCertificate:
		principal, ok := peerCertificatePrincipal(conn)
		if !ok {
			return protocol.TokenExchangeResp{}, fmt.Errorf("client certificate is required")
		}
		return s.issueToken(principal, false, now)
	default:
		return protocol.TokenExchangeResp{}, fmt.Errorf("unsupported grant_type %q", req.GrantType)
	}
}

func (s *Server) lookupBootstrapToken(token string) (AccessToken, bool) {
	if token != "" && secureTokenEqual(token, s.AuthToken) {
		return AccessToken{Token: s.AuthToken, Principal: "developer", ReadOnly: false}, true
	}
	for _, candidate := range s.AccessTokens {
		if candidate.Token != "" && secureTokenEqual(token, candidate.Token) {
			if candidate.Principal == "" {
				candidate.Principal = "collaborator"
			}
			return candidate, true
		}
	}
	return AccessToken{}, false
}

func verifyHS256JWT(token string, key []byte, now time.Time) (jwtClaims, error) {
	headerB64, rest, ok := strings.Cut(token, ".")
	if !ok {
		return jwtClaims{}, fmt.Errorf("invalid jwt")
	}
	payloadB64, sigB64, ok := strings.Cut(rest, ".")
	if !ok || strings.Contains(sigB64, ".") {
		return jwtClaims{}, fmt.Errorf("invalid jwt")
	}
	headerJSON, err := base64.RawURLEncoding.DecodeString(headerB64)
	if err != nil {
		return jwtClaims{}, fmt.Errorf("invalid jwt header")
	}
	var header jwtHeader
	if err := json.Unmarshal(headerJSON, &header); err != nil || !strings.EqualFold(header.Alg, "HS256") {
		return jwtClaims{}, fmt.Errorf("jwt alg must be HS256")
	}
	sig, err := base64.RawURLEncoding.DecodeString(sigB64)
	if err != nil {
		return jwtClaims{}, fmt.Errorf("invalid jwt signature")
	}
	mac := hmac.New(sha256.New, key)
	_, _ = mac.Write([]byte(headerB64 + "." + payloadB64))
	if subtle.ConstantTimeCompare(mac.Sum(nil), sig) != 1 {
		return jwtClaims{}, fmt.Errorf("jwt signature rejected")
	}
	payloadJSON, err := base64.RawURLEncoding.DecodeString(payloadB64)
	if err != nil {
		return jwtClaims{}, fmt.Errorf("invalid jwt payload")
	}
	var claims jwtClaims
	if err := json.Unmarshal(payloadJSON, &claims); err != nil {
		return jwtClaims{}, fmt.Errorf("invalid jwt claims")
	}
	if claims.Sub == "" || claims.Exp <= now.Unix() {
		return jwtClaims{}, fmt.Errorf("jwt subject or expiry rejected")
	}
	return claims, nil
}

func signHS256JWT(claims jwtClaims, key []byte) (string, error) {
	header, err := json.Marshal(jwtHeader{Alg: "HS256", Typ: "JWT"})
	if err != nil {
		return "", err
	}
	payload, err := json.Marshal(claims)
	if err != nil {
		return "", err
	}
	headerB64 := base64.RawURLEncoding.EncodeToString(header)
	payloadB64 := base64.RawURLEncoding.EncodeToString(payload)
	mac := hmac.New(sha256.New, key)
	_, _ = mac.Write([]byte(headerB64 + "." + payloadB64))
	return headerB64 + "." + payloadB64 + "." + base64.RawURLEncoding.EncodeToString(mac.Sum(nil)), nil
}

func peerCertificatePrincipal(conn net.Conn) (string, bool) {
	tlsConn, ok := conn.(*tls.Conn)
	if !ok {
		return "", false
	}
	certs := tlsConn.ConnectionState().PeerCertificates
	if len(certs) == 0 {
		return "", false
	}
	principal := sanitizePrincipal(certs[0].Subject.CommonName)
	if principal == "" {
		return "", false
	}
	return principal, true
}

func sanitizePrincipal(value string) string {
	value = strings.TrimSpace(value)
	if value == "" {
		return ""
	}
	var b strings.Builder
	for _, r := range value {
		if unicode.IsLetter(r) || unicode.IsDigit(r) || r == '.' || r == '_' || r == '-' || r == '@' {
			b.WriteRune(r)
		}
		if b.Len() >= 64 {
			break
		}
	}
	return b.String()
}
