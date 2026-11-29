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
- A bounded workspace scanner feeds external changes into the journal; clients poll, acknowledge, and resync when needed.
- Optional TLS protects non-loopback traffic. Health/status stay loopback-only, and JSONL audits omit request payloads.

## Deliberate boundaries

- Watch changes are pulled from a sequence journal instead of pushed on a second transport stream.
- Lease/oplock invalidation is not negotiated.
- Recovery reopens known handles and preserves delete-on-close intent, but it does not replay unacknowledged application writes.
- An actual drive-letter smoke needs WinFsp installed on the executing Windows host.
