# Windows-first architecture

## Goal

Deliver a Windows-first, editor-optimized remote filesystem whose visible behavior is close to local storage for development workloads.

## Layering

```text
Windows applications (editors, Git, terminals)
        |
WinFsp runtime and Cgofuse host
        |
Writable mount core
        |
Recovering protocol client
        |
Bounded TCP transport (optional TLS)
        |
Authenticated server runtime
        |
Workspace backend, caches, journal, external watcher
```

## Current implementation

- The real Windows mount host uses pinned Cgofuse v1.6.0 source and its no-CGO WinFsp loader.
- `internal/mountcore` owns normalized paths, local handles, writable flows, and client-side cache invalidation.
- `internal/clientcore` owns serialized RPC, heartbeat, reconnect/resume, handle recovery, node revalidation, and watch resubscription.
- The server binds every session-scoped object to its owner, enforces request bounds, prevents workspace path escape, and maps safe protocol errors.
- Windows-specific backend helpers provide share-compatible opens and atomic replacement.
- Windows coalesces directory notifications by path at the configured watch interval. The server reconciles the tree every 30 seconds or at the next watch tick, whichever is later. Directory moves and notification overflows trigger earlier reconciliation. Other platforms and filesystems without native notifications use polling.
- The default workspace scan limit is 50,000 entries. An oversized tree leaves file access available and reports degraded watcher health. A failed walk keeps the previous snapshot, invalidates cached metadata and signals a gap in the journal. Successful reconciliation restores watcher health.
- Watch snapshots follow the same directory exclusions as the scanner. The replay sequence is captured before walking, so clients can see an event twice. WinFsp clears its caches on overflow and acknowledges the reported sequence after invalidation. Other clients can still request a snapshot.
- The RPC deadline includes waiting for the connection. A request that expires before transmission leaves the connection usable. A partial frame or a response timeout closes the stream and wakes session maintenance.
- The scheduler prefers a successful TCP connection, then UDP, then relay. Loopback candidates are shared only when both control connections are local to the scheduler.
- Optional TLS protects non-loopback traffic. Health/status stay loopback-only, and JSONL audits omit request payloads.

## File transfers and directory enumeration

With `binary-data-v1` negotiated, write requests and read responses larger than 32 KiB borrow the original payload until the synchronous send returns. A raw TCP socket accepts the header and data in a scatter/gather write. TLS and other writers receive a combined first block of 16 KiB followed by the remaining data. Small transfers and JSON messages keep a single frame buffer. Frame layout, size checks and RPC deadlines are unchanged.

A final lookup made during a cold attribute request already returns the complete node. A cached path or a request for the root still requires an explicit attribute refresh. Each Windows directory handle keeps at most the unused tail of one 256-entry page from its server snapshot. Cgofuse resumes by numeric offset and the native dispatcher by filename in server order. A different offset or marker, an invalidation or a recovered cursor prevents reuse of a mismatched tail. A late page cannot extend the lifetime of cached metadata or overwrite a newer refresh. A watch batch invalidates matching paths and descendants in one cache walk.

## Scheduled connections

The scheduler uses TCP for registration, route selection and relay traffic. It also listens on the same numeric UDP port for address discovery. For example, a scheduler on port 17900 uses TCP 17900 and UDP 17900. Its default address is loopback. Configure a reachable scheduler address for separate hosts. The workspace file service can keep its loopback listener.

- Each endpoint binds UDP to the interface used by its TCP connection to the scheduler. For automatic candidates the scheduler sends a one-time challenge over TCP and observes the address and port of the answering UDP socket. The workspace refreshes this mapping at each 10-second heartbeat. Discovery takes at most 350 ms of waiting per observation. Without an observation, the endpoints can still use their local candidates or the relay.
- For UDP the client requires a reply specific to this attachment. The workspace must also confirm that it connected to the file service. Some networks will still require relay.
- When the workspace supports ticketed probes and offers both transports, TCP gets a 20 ms head start. UDP then starts while the TCP dial is pending, or immediately if TCP failed earlier. A successful TCP dial still wins. With default timeouts the two probe windows together take about 420 ms at most, excluding scheduler exchanges. Legacy probes remain sequential.
- One workspace socket handles multiple clients. Each pending handshake matches its own probe. Once confirmed, an address and port identify one stream with independent sequence numbers, retransmission timers and receive limits. Closing one client leaves the other streams and the workspace mapping intact. Legacy handshakes without a ticket-specific probe run one at a time.
- Each UDP stream starts with 16 data packets in flight and can grow to 128. A loss reduces the window. The retransmission timeout follows observed round-trip times, backs off on repeated losses and excludes samples from retransmitted packets. Each receiver buffers up to 256 KiB and acknowledges out-of-order packets that it can retain.
- A relay becomes available after the workspace connects to the file service and joins the relay. The scheduler waits up to 2 seconds for workspace readiness. The client has a 5-second budget covering setup and any fresh relay ticket after a rejected direct route. A shorter caller deadline takes precedence.
- After three distinct acknowledgments beyond a gap, UDP allows one quarter of the smoothed round-trip time, bounded to 8–40 ms, for reordering. It can then resend up to four missing packets early. The normal timeout handles remaining gaps. A burst reduces the window once.
- The retransmission timer accounts for recent delay peaks. As long as acknowledgments advance the contiguous prefix, the sender allows the next packet up to 100 ms of extra time before a normal timeout. A sustained increase in round-trip time can reduce the window once per write to avoid filling a slow link's queue. The next write can grow the window again. Three seconds without contiguous progress still ends the stream.
- Upgrade the scheduler, workspace server and desktop client together for the full handshake. Older deployments can continue to use the original scheduling messages. The optional mount TLS connection still terminates at the workspace server.
- After a successful wizard check, the desktop app can skip the next duplicate remote check for up to 30 seconds. Changes to connection settings or the CA bundle invalidate it. The app always checks WinFsp and the selected drive again. The mount opens an independent route and authenticates with the workspace.

Scheduler control messages are JSON lines limited to 64 KiB including the newline. File transfers use the raw stream after redemption. Each UDP receiver reuses buffers up to 32 KiB and releases larger buffers once drained.

### Reconnects and route quality

Each local mount endpoint remembers its own route history. If direct candidates fail, a direct connection breaks or the client sees sustained UDP retries, new connections use the relay for 30 seconds. The retry threshold requires two consecutive batches of at least 64 original outbound packets with at least one retransmission per five originals in each batch. The client samples after writes. An isolated burst or a local close does not divert the next connection.

After the cooldown, one new connection can try direct again while concurrent connections use the relay. Repeated unsuccessful direct trials extend the cooldown to 60 and then 120 seconds. A successful trial resets the delay. If the relay itself fails, the next connection can try direct early. An older relay closing cannot cancel a newer cooldown.

A route decision applies only to new connections. Existing streams continue until they close or fail. Session maintenance resumes the mount and recovers file handles after a disconnect. The forwarder never replays application writes across routes.

Session maintenance reconnects immediately after detecting a broken connection. With default settings, the first unsuccessful attempt waits one second. Subsequent delays double up to the shorter of five seconds and the heartbeat interval, with up to 25% random shortening to spread out retries. An explicit initial delay is also the minimum wait. Cancellation interrupts the built-in TCP dial, TLS handshake and session recovery exchange. A custom dial function must enforce its own timeout.

Desktop status and diagnostic exports include `route` for scheduled mounts. The desktop polls every 1.8 seconds. The snapshot identifies the most recently connected active stream or, when there are none, the last selected path. It counts active connections, uploaded and downloaded payload bytes, changes between consecutive route selections and direct failures. These totals reset on unmount. Setup time includes route negotiation. UDP round-trip time, retransmission timeout, window, original packets and retries describe the current client sender. A lost ACK can cause a retry. The client has no measurement of the workspace sender's retries during downloads. Reading these counters adds no network traffic.

### Desktop diagnostics

Open **诊断** in the desktop app to review the current mount. **刷新状态** reads the local snapshot and checks for WinFsp. It sends no test traffic to the remote filesystem. Direct mounts without a scheduler have no route measurements. The UDP latency warning starts at 200 ms and is informational. It does not switch routes.

- The upload and download rates include all streams on the local endpoint. Each rate uses bytes per second averaged over eight half-second buckets. Empty buckets count as zero during startup. When the last connection closes, the rates reset and the byte totals remain until unmount.
- The scheduler client records the last 24 selections, switches, upstream disconnects, failed connection attempts and periods of sustained UDP retries. The diagnostic page shows the newest events first. The JSON array is chronological. A failed attempt to add another connection can coexist with a working stream.
- A failed check or mount records a timestamp, stage and reason. For example, `workspace_offline` indicates missing registration and `relay_capacity` indicates the scheduler rejected a new relay reservation. A failed check or unexpected mount exit can retain its preceding route events without retaining a live endpoint. A successful retry clears the failure.

**复制信息** and **导出报告** use the same version 2 JSON schema. The report contains application and runtime versions, OS and architecture, local component availability, mount flags, counters and fixed failure codes. Read live routing data from `status.route` and a failed attempt from `status.failure`. The report excludes server addresses, workspace identifiers, local paths, authentication material, tickets, raw errors and process logs. It replaces the older export of the entire local status. Saving a file requires choosing a destination in the desktop application.

### Resource lifetime

Each mount caches up to 16,384 paths plus the root. Writes to the cache inspect up to four entries for expiry. Snapshots, change invalidation and recovery also remove expired entries during their existing scans. Eviction leaves open files and directory cursors intact. The next lookup can fetch metadata again.

The server rejects new operations at lease expiry and waits for requests already using the session to finish before reclaiming their resources. A delayed heartbeat cannot shorten a renewed lease or reactivate an expired session. Concurrent retries to restore the same watch share a single subscription. Shutdown drains the workers before clearing sessions, handles, cursors and watches.

### Relay limits

All three scheduler limits default to zero (unlimited). For example, this configuration allows 64 simultaneous relays, at most 8 per workspace, with an aggregate payload budget of 16 MiB/s.

```powershell
go run ./cmd/devmount-schedule -relay-max-sessions 64 -relay-max-per-workspace 8 -relay-bytes-per-second 16777216
```

The scheduler reserves one slot per relay ticket before requesting the workspace connection. A full pool rejects new relay requests immediately. Failed setup, ticket expiry and completed transfers release the slot. Disconnecting or replacing a workspace registration retires its pending tickets. Paired relays continue until a data connection closes. The scheduler checks for early EOF on the first side without consuming buffered payload. If that side already sent data, its slot can remain reserved until pairing or the 5-second ticket timeout. The terminal view shows reservations, rejections and configured limits. Direct traffic and scheduler control messages are outside the relay budget.

Both forwarding directions share a single budget, including TLS and file-protocol overhead. Active writers take turns requesting up to 10 ms of traffic at a time, bounded by one byte and 32 KiB. Idle credit is capped at 20 ms with a minimum of one byte. A writer releases its turn before socket I/O. Size the budget for concurrent transfers and RPC deadlines. A 4 MiB block alone needs at least 4 seconds at 1 MiB/s, before accounting for competing streams and framing. The default client request timeout is 10 seconds.

### Weak-link tests

Run the virtual-clock profiles and the loopback TLS network-switch test separately.

```powershell
go test -count=1 -v -run '^Test(UDPWeakLink|UDPShortOutage|DirectProbeBudget)$' ./internal/schedule
go test -count=1 -v -run '^Test(RecoveryBacksOffDuringOutage|RecoveryCancellationInterrupts.*)$' ./internal/clientcore
go test -count=1 -v -run '^TestScheduledInterruptedRelayWriteRecoversOnUDP$' ./tests/integration
```

The UDP profiles transfer 128,000 bytes and verify the result byte for byte. They simulate propagation, packet spacing, reordering and deterministic first-transmission losses. The reported elapsed time is simulated link time. The loopback test interrupts a partially forwarded 1 MiB write on a 128 KiB/s relay, observes an offline retry and resumes the same session over UDP. It checks the last flushed contents and writes again through the original local handle.

### UDP benchmark

Run `go test -run '^$' -bench '^BenchmarkUDPStream$' -benchtime=1x -count=5 ./internal/schedule` to measure fresh connections. Each sample sends 256 KiB in eight 32 KiB writes and verifies the received data. The benchmark delays ACKs locally by 0, 50 or 100 ms. File server work, TLS and disk access are outside this measurement.

## Deliberate boundaries

- Watch changes are pulled from a sequence journal instead of pushed on a second transport stream.
- Lease/oplock invalidation is not negotiated.
- Recovery reopens known handles and preserves delete-on-close intent, but it does not replay unacknowledged application writes.
- An actual drive-letter smoke needs WinFsp installed on the executing Windows host.
