package desktop

import (
	"bytes"
	"encoding/json"
	"os"
	"strings"
	"testing"
	"time"

	"developer-mount/internal/clientcore"
)

func TestScheduledMountReportsLiveRoute(t *testing.T) {
	for _, tc := range []struct {
		path, via string
		tcp, udp  []string
	}{
		{path: "peer", via: "tcp"},
		{path: "peer", via: "udp", tcp: []string{}},
		{path: "relay", via: "relay", tcp: []string{}, udp: []string{}},
	} {
		t.Run(tc.via, func(t *testing.T) {
			f := newMountFixtureWithCandidates(t, tc.tcp, tc.udp)
			initial, err := f.manager.Mount(f.config)
			if err != nil {
				t.Fatal(err)
			}
			if initial.Route == nil || initial.Route.Path != tc.path || initial.Route.Via != tc.via {
				t.Fatalf("missing initial %s/%s route", tc.path, tc.via)
			}

			// The process stub only records its arguments. Exercise the exact
			// endpoint it received, including both directions of a real RPC.
			data, err := os.ReadFile(f.argsFile)
			if err != nil {
				t.Fatal(err)
			}
			args := strings.Split(strings.ReplaceAll(string(data), "\r\n", "\n"), "\n")
			client := clientcore.New(flagValue(args, "-addr"))
			if err := client.Connect(); err != nil {
				t.Fatal(err)
			}
			defer client.Close()
			if _, err := client.Hello(); err != nil {
				t.Fatal(err)
			}
			if _, err := client.Auth(f.config.Token); err != nil {
				t.Fatal(err)
			}
			deadline := time.Now().Add(2 * time.Second)
			for {
				route := f.manager.Status().Route
				if route != nil && route.Active == 1 && route.UploadBytes > initial.Route.UploadBytes && route.DownloadBytes > initial.Route.DownloadBytes {
					break
				}
				if time.Now().After(deadline) {
					t.Fatal("live route counters did not advance independently of the initial snapshot")
				}
				time.Sleep(10 * time.Millisecond)
			}

			diag := f.manager.Diagnostics()
			route := diag.Status.Route
			if route == nil || route.Path != tc.path || route.Via != tc.via || route.Active != 1 || route.UploadBytes == 0 || route.DownloadBytes == 0 {
				t.Fatal("diagnostics omitted the active route or its traffic")
			}
			if tc.via == "udp" {
				if route.UDP == nil || route.UDP.SentPackets == 0 || route.UDP.Window == 0 || route.UDP.RTOMillis == 0 {
					t.Fatal("missing UDP traffic and congestion statistics")
				}
			} else if route.UDP != nil {
				t.Fatal("non-UDP route reported UDP statistics")
			}
			exported, err := json.Marshal(diag)
			if err != nil {
				t.Fatal(err)
			}
			for _, field := range []string{"route", "path", "via", "active", "uploadBytes", "downloadBytes"} {
				if !bytes.Contains(exported, []byte(`"`+field+`":`)) {
					t.Errorf("export missing %q", field)
				}
			}
			if bytes.Contains(exported, []byte(f.config.Token)) || bytes.Contains(exported, []byte(f.config.RelayCredential)) || bytes.Contains(exported, []byte(`"ticket":`)) {
				t.Fatal("export contains credentials or ticket field")
			}
			for _, session := range f.scheduler.Snapshot().Sessions {
				if bytes.Contains(exported, []byte(session.Ticket)) {
					t.Fatal("export contains a scheduling ticket")
				}
			}

			status, err := f.manager.Unmount()
			if err != nil {
				t.Fatal(err)
			}
			if status.Route != nil {
				t.Fatal("unmount retained the route")
			}
			assertNoRouteInDiagnostics(t, f.manager)
		})
	}
}

func TestUnscheduledMountOmitsRoute(t *testing.T) {
	f := newMountFixture(t)
	f.config.Address = f.serverAddr
	f.config.ScheduleAddr, f.config.WorkspaceID, f.config.RelayCredential = "", "", ""
	status, err := f.manager.Mount(f.config)
	if err != nil {
		t.Fatal(err)
	}
	if status.Route != nil {
		t.Fatal("plain mount reported a scheduled route")
	}
	assertNoRouteInDiagnostics(t, f.manager)
}

func assertNoRouteInDiagnostics(t *testing.T, manager *Manager) {
	t.Helper()
	data, err := json.Marshal(manager.Diagnostics())
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(data, []byte(`"route":`)) {
		t.Fatal("diagnostics must omit route when no tunnel is present")
	}
}
