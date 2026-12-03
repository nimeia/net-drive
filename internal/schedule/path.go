package schedule

// Observation is what a peer learned before choosing a path.
// Routable lists candidate addresses that accepted a TCP probe.
// PunchOK is true when the UDP punch exchange completed.
type Observation struct {
	Routable []string
	PunchOK  bool
}

// Choice is the direct-versus-relay decision.
// Via is "peer" or "relay". Kind is "tcp", "udp", or "relay".
// Addr is the TCP candidate to dial when Kind is "tcp".
type Choice struct {
	Via  string
	Kind string
	Addr string
}

// ChoosePath prefers a TCP candidate that already answered, then a completed
// UDP punch, and otherwise the relay. It does not open sockets.
func ChoosePath(obs Observation) Choice {
	for _, addr := range obs.Routable {
		if addr != "" {
			return Choice{Via: "peer", Kind: "tcp", Addr: addr}
		}
	}
	if obs.PunchOK {
		return Choice{Via: "peer", Kind: "udp"}
	}
	return Choice{Via: "relay", Kind: "relay"}
}
