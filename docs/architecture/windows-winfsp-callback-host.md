# WinFsp/Cgofuse callback host

The Windows host is a real Cgofuse `FileSystemHost`, not a placeholder shell. The repository pins the official `github.com/winfsp/cgofuse` v1.6.0 source through a local module replacement so Windows builds remain reproducible.

## Runtime path

```text
WinFsp kernel/runtime
  -> Cgofuse FileSystemHost
  -> internal/winfsp fuseFileSystem
  -> callbacks and adapter
  -> internal/mountcore
  -> internal/clientcore
  -> authenticated Developer Mount protocol
  -> server metadata backend
```

The host implements volume statistics, access/attributes, create/open/read/write/flush/fsync/truncate/release, unlink, rename, create/remove directory, open/read/release directory, and stable directory offsets. NTSTATUS-like callback results are translated to FUSE errno values, including not-found, collision, access denied, invalid handle, type mismatch, and non-empty directory.

The client simultaneously runs:

- session heartbeat, reconnect, resume, handle recovery, node revalidation, and watch resubscription;
- recursive journal polling, acknowledgement, overflow resync, and mount-cache invalidation.

Ctrl+C cancels both loops and asks Cgofuse to unmount. Mount failures—such as a missing WinFsp runtime—are returned as explicit errors.

## Build

The Windows host uses Cgofuse's no-CGO Windows loader:

```powershell
$env:CGO_ENABLED = "0"
$env:GOOS = "windows"
$env:GOARCH = "amd64"
go build ./cmd/devmount-winfsp
```

The standard build and package scripts set these values automatically.

## Run

Install WinFsp first, start the server, then:

```powershell
.\devmount-winfsp.exe -op mount -mount-point M: -token $env:DEVMOUNT_AUTH_TOKEN
```

TLS client flags are `-tls-ca`, `-tls-server-name`, and the development-only `-tls-insecure-skip-verify`.

## Verification boundary

Cross-platform callback tests, Windows-tagged host tests, protocol integration tests, and a Windows/amd64 no-CGO build run automatically. A drive-letter smoke test must run on a Windows machine with WinFsp installed; absence of the runtime is treated as an environment prerequisite failure rather than silently falling back to a mock mount.
