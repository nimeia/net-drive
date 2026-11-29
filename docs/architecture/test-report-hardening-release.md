# Hardening and release verification

This pass closes the security, lifecycle, writable-mount, observability, and release gaps found in the project audit.

## Correctness and security

- Bound concurrent connections plus frame, read/write, directory, watcher, and recovery request sizes.
- Bind authenticated sessions and handles/cursors/watches to their owning connection/session.
- Use randomized session identifiers and constant-time token comparison with failed-auth throttling.
- Reject path traversal and symlink escape outside the configured workspace.
- Implement Windows case-insensitive lookup, sharing behavior, atomic replace, handle locking, and subtree mapping updates.
- Sanitize protocol errors so filesystem and internal details do not leak to clients.

## Lifecycle and consistency

- Maintain heartbeats and reconnect/resume sessions.
- Idempotently recover file handles and directory cursors, revalidate nodes, and resubscribe watches after reconnect.
- Detect bounded external workspace changes and invalidate server/client caches.
- Cleanly close directory cursors, handles, watches, connections, and the WinFsp host.
- Support writable editor flows, directory creation/removal, and delete-on-close.

## Operations and release

- Real readiness checks and runtime/cache/watcher counters on loopback-only status HTTP.
- Optional TLS 1.2+ transport and environment-sourced auth tokens.
- Permission-restricted JSONL audit logs with request outcome metadata but no request payloads.
- Reproducible no-CGO Windows builds, CI on Windows and Linux, benchmark thresholds, bounded packaging, third-party licensing, and SHA-256 output.

## Automated verification

The repository's release checks are:

```text
go test ./...
go vet ./...
CGO_ENABLED=0 GOOS=windows GOARCH=amd64 go build ./...
scripts/benchmark_gate.ps1
scripts/build.ps1
scripts/package.ps1
git diff --check
```

The TLS integration test generates a short-lived self-signed test certificate and exercises Hello/Auth/CreateSession/GetAttr over TLS. Binary smoke tests verify status output and audit records. External-watch and writable directory tests exercise the remaining end-to-end paths.

The only environment-specific validation not runnable on machines without WinFsp is creating an actual Windows drive letter. The host is nevertheless compiled from the real Cgofuse implementation and its callbacks are tested directly.
