package client

import (
	"crypto/tls"

	"developer-mount/internal/clientcore"
)

type Client = clientcore.Client

func New(addr string) *Client {
	return clientcore.New(addr)
}

func LoadTLSConfig(caFile, serverName string, insecureSkipVerify bool) (*tls.Config, error) {
	return clientcore.LoadTLSConfig(caFile, serverName, insecureSkipVerify)
}

func decodeInto(payload []byte, out any) error {
	return clientcore.DecodeInto(payload, out)
}
