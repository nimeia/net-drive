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
- The scheduler prefers a successful TCP connection, then UDP, then relay. The UDP stream allows 16 packets in flight, retries unacknowledged packets, reassembles out-of-order packets and bounds queued receive data to 256 KiB. Loopback candidates are shared only when both control connections are local to the scheduler.
- Optional TLS protects non-loopback traffic. Health/status stay loopback-only, and JSONL audits omit request payloads.

## Deliberate boundaries

- Watch changes are pulled from a sequence journal instead of pushed on a second transport stream.
- Lease/oplock invalidation is not negotiated.
- Recovery reopens known handles and preserves delete-on-close intent, but it does not replay unacknowledged application writes.
- An actual drive-letter smoke needs WinFsp installed on the executing Windows host.
