package clientcore

import (
	"encoding/base64"
	"encoding/json"
	"slices"
	"strings"
	"time"

	"developer-mount/internal/protocol"
)

func (c *Client) Hello() (protocol.HelloResp, error) {
	state := c.SnapshotState()
	resp, err := requestDecode[protocol.HelloResp](c, protocol.ChannelControl, protocol.OpcodeHelloReq, protocol.HelloReq{
		ClientName:                state.ClientName,
		ClientVersion:             state.ClientVersion,
		SupportedProtocolVersions: []uint8{protocol.Version},
		Capabilities:              protocol.DefaultCapabilities(),
	})
	if err != nil {
		return protocol.HelloResp{}, err
	}
	c.stateMu.Lock()
	c.state.ServerName = resp.ServerName
	c.state.ServerVersion = resp.ServerVersion
	c.state.SelectedProtocolVersion = resp.SelectedProtocolVersion
	c.state.ServerCapabilities = append([]string(nil), resp.Capabilities.Features...)
	c.stateMu.Unlock()
	return resp, nil
}

func (c *Client) ExchangeToken(grantType, assertion string) (protocol.TokenExchangeResp, error) {
	return requestDecode[protocol.TokenExchangeResp](c, protocol.ChannelControl, protocol.OpcodeTokenExchangeReq, protocol.TokenExchangeReq{
		GrantType: grantType,
		Assertion: assertion,
	})
}

func (c *Client) Authenticate(token string) (protocol.AuthResp, error) {
	if slices.Contains(c.SnapshotState().ServerCapabilities, protocol.FeatureTokenExchange) {
		grant := protocol.GrantBootstrap
		if looksLikeJWT(token) {
			grant = protocol.GrantJWTBearer
		}
		if resp, err := c.ExchangeToken(grant, token); err == nil && resp.Token != "" {
			token = resp.Token
		} else if grant == protocol.GrantJWTBearer {
			return protocol.AuthResp{}, err
		}
	}
	return c.Auth(token)
}

func (c *Client) Auth(token string) (protocol.AuthResp, error) {
	resp, err := requestDecode[protocol.AuthResp](c, protocol.ChannelControl, protocol.OpcodeAuthReq, protocol.AuthReq{
		Scheme: "dev-token",
		Token:  token,
	})
	if err != nil {
		return protocol.AuthResp{}, err
	}
	c.stateMu.Lock()
	c.state.PrincipalID = resp.PrincipalID
	c.state.DisplayName = resp.DisplayName
	c.state.GrantedFeatures = append([]string(nil), resp.GrantedFeature...)
	c.stateMu.Unlock()
	return resp, nil
}

func (c *Client) CreateSession(clientInstanceID string, leaseSeconds uint32) (protocol.CreateSessionResp, error) {
	resp, err := requestDecode[protocol.CreateSessionResp](c, protocol.ChannelControl, protocol.OpcodeCreateSessionReq, protocol.CreateSessionReq{
		ClientInstanceID:      clientInstanceID,
		RequestedLeaseSeconds: leaseSeconds,
		MountName:             c.SnapshotState().MountName,
		ExtraIgnoreDirs:       append([]string(nil), c.ExtraIgnoreDirs...),
	})
	if err != nil {
		return protocol.CreateSessionResp{}, err
	}
	c.setSessionID(resp.SessionID)
	c.stateMu.Lock()
	c.state.ClientInstanceID = clientInstanceID
	c.state.LeaseSeconds = resp.LeaseSeconds
	c.state.SessionExpiresAt = resp.ExpiresAt
	c.state.SessionState = resp.State
	c.stateMu.Unlock()
	return resp, nil
}

func (c *Client) ResumeSession(sessionID uint64, clientInstanceID string) (protocol.ResumeSessionResp, error) {
	prev := c.sessionID()
	c.setSessionID(sessionID)
	resp, err := requestDecode[protocol.ResumeSessionResp](c, protocol.ChannelControl, protocol.OpcodeResumeSessionReq, protocol.ResumeSessionReq{
		SessionID:           sessionID,
		ClientInstanceID:    clientInstanceID,
		LastKnownServerTime: protocol.NowRFC3339(time.Now()),
	})
	if err != nil {
		c.setSessionID(prev)
		return protocol.ResumeSessionResp{}, err
	}
	c.setSessionID(resp.SessionID)
	c.stateMu.Lock()
	c.state.ClientInstanceID = clientInstanceID
	c.state.LeaseSeconds = resp.LeaseSeconds
	c.state.SessionExpiresAt = resp.ExpiresAt
	c.state.SessionState = resp.State
	c.stateMu.Unlock()
	return resp, nil
}

func (c *Client) Heartbeat() (protocol.HeartbeatResp, error) {
	resp, err := requestDecode[protocol.HeartbeatResp](c, protocol.ChannelControl, protocol.OpcodeHeartbeatReq, protocol.HeartbeatReq{
		SessionID:  c.sessionID(),
		ClientTime: protocol.NowRFC3339(time.Now()),
	})
	c.setHeartbeatResult(err)
	if err != nil {
		return protocol.HeartbeatResp{}, err
	}
	c.stateMu.Lock()
	c.state.SessionExpiresAt = resp.ExpiresAt
	c.state.SessionState = resp.State
	c.stateMu.Unlock()
	return resp, nil
}

func looksLikeJWT(token string) bool {
	if strings.HasPrefix(token, "dm1.") {
		return false
	}
	headerB64, rest, ok := strings.Cut(token, ".")
	if !ok {
		return false
	}
	_, sig, ok := strings.Cut(rest, ".")
	if !ok || sig == "" || strings.Contains(sig, ".") {
		return false
	}
	headerJSON, err := base64.RawURLEncoding.DecodeString(headerB64)
	if err != nil {
		return false
	}
	var header struct {
		Alg string `json:"alg"`
	}
	return json.Unmarshal(headerJSON, &header) == nil && strings.EqualFold(header.Alg, "HS256")
}
