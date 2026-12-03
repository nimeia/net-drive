package integration

import "testing"

func TestDirectOrRelay(t *testing.T) {
	t.Run("tcp candidate", func(t *testing.T) {
		srvAddr, clientTLS := startTLSWorkspace(t)
		svc, schedAddr := startScheduler(t)
		registerWorkspace(t, schedAddr, "ws-tcp", srvAddr, nil, nil)
		endpoint := openClientEndpoint(t, schedAddr, "ws-tcp", nil, nil, svc)
		if endpoint.Path != "peer" {
			t.Fatalf("Path = %q, want peer", endpoint.Path)
		}
		cli, session := exchangeSession(t, endpoint.Addr, clientTLS, "peer-tcp")
		defer cli.Close()
		if session == 0 {
			t.Fatal("session id = 0")
		}
		if svc.RelayBytes() != 0 {
			t.Fatalf("RelayBytes = %d, want 0", svc.RelayBytes())
		}
		if svc.PeerBytes() == 0 {
			t.Fatal("PeerBytes = 0, want mount-protocol bytes on the peer path")
		}
	})

	t.Run("udp punch", func(t *testing.T) {
		srvAddr, clientTLS := startTLSWorkspace(t)
		svc, schedAddr := startScheduler(t)
		dead := []string{"127.0.0.1:1"}
		registerWorkspace(t, schedAddr, "ws-udp", srvAddr, dead, nil)
		endpoint := openClientEndpoint(t, schedAddr, "ws-udp", dead, nil, svc)
		if endpoint.Path != "peer" {
			t.Fatalf("Path = %q, want peer", endpoint.Path)
		}
		cli, session := exchangeSession(t, endpoint.Addr, clientTLS, "peer-udp")
		defer cli.Close()
		if session == 0 {
			t.Fatal("session id = 0")
		}
		if svc.RelayBytes() != 0 {
			t.Fatalf("RelayBytes = %d, want 0", svc.RelayBytes())
		}
		if svc.PeerBytes() == 0 {
			t.Fatal("PeerBytes = 0, want mount-protocol bytes on the punched path")
		}
	})

	t.Run("unreachable", func(t *testing.T) {
		srvAddr, clientTLS := startTLSWorkspace(t)
		svc, schedAddr := startScheduler(t)
		dead := []string{"127.0.0.1:1"}
		registerWorkspace(t, schedAddr, "ws-unreachable", srvAddr, dead, dead)
		endpoint := openClientEndpoint(t, schedAddr, "ws-unreachable", dead, dead, svc)
		if endpoint.Path != "relay" {
			t.Fatalf("Path = %q, want relay", endpoint.Path)
		}
		cli, session := exchangeSession(t, endpoint.Addr, clientTLS, "relay-fallback")
		defer cli.Close()
		if session == 0 {
			t.Fatal("session id = 0")
		}
		if svc.PeerBytes() != 0 {
			t.Fatalf("PeerBytes = %d, want 0", svc.PeerBytes())
		}
		if svc.RelayBytes() == 0 {
			t.Fatal("RelayBytes = 0, want the relay splice to count the mount payload")
		}
	})
}
