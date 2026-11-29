# Local Store Candidate Validation — 2026-07-29

## Candidate

- Product: Developer Mount
- Version: 0.9.0
- Architecture: x64
- Package: `DeveloperMount-0.9.0-x64.msi`
- SHA-256:
  `4f4d567a1fbb86f77ff73a13c642b7f38a18ab32f26d0dbe95a789a20329b681`
- Package type: per-user, offline MSI
- Signing status: unsigned local engineering candidate
- Embedded Go toolchain: Go 1.26.5

This record validates the exact unsigned engineering candidate above. Signing
changes the MSI hash, so all hash-specific, signature, Defender, install, and
clean-host checks must be repeated on the final timestamp-signed artifact.

## Build and automated checks

- Full Go test suite: passed
- Go vet: passed
- Go module integrity verification: passed
- `govulncheck -show verbose ./...`: no vulnerabilities found
- npm audit using the official npm registry: 0 vulnerabilities
- Frontend production build: passed
- Sites worker tests: 4 passed, 0 failed
- Benchmark regression gate: passed
- WiX build: passed with 0 warnings and 0 errors
- Store artifact validation: passed
- Partner Center draft/finalizer smoke test: passed
- Unsigned final-submission guard: passed; unsigned artifacts were rejected
- Authenticode and RFC 3161 timestamp smoke test: passed for both PE files and
  the MSI; the one-day test certificate and signed copies were removed
- Offline Windows Sandbox bundle generation: passed for the exact candidate hash
- Third-party license collection: 83 entries
- Prepared screenshots: 5
- Prepared 1:1 box art and 2:3 poster art: passed dimension checks

The release was rebuilt after upgrading from Go 1.26.1 to Go 1.26.5 and from
`golang.org/x/sys` 0.30.0 to 0.44.0. It was also rebuilt after upgrading Vite
to 6.4.3 and pinning PostCSS to 8.5.18.

## PE and installer validation

- `DeveloperMount.exe` is AMD64 PE32+ with ASLR, high-entropy ASLR, and DEP/NX
- `devmount-winfsp.exe` is AMD64 PE32+ with ASLR, high-entropy ASLR, and DEP/NX
- No writable executable PE section was found
- MSI product name, version, manufacturer, UpgradeCode, language, and code page
  passed automated checks
- MSI SHA-256 sidecar and release manifest match the exact candidate
- MSI and both installed executables are intentionally unsigned in this
  engineering candidate

## Local installation lifecycle

Logs:

- `dist/local-install-validation/4f4d567a1fbb/install.log`
- `dist/local-install-validation/4f4d567a1fbb/uninstall.log`

Results:

- Silent install with `/qn /norestart`: passed
- Application and mount-host files installed: passed
- Start menu shortcut installed: passed
- Standard-user application launch: passed
- Second launch activated/returned to the single running instance: passed
- Graceful window close: passed
- Silent uninstall: passed
- Installed files and Start menu shortcut removed: passed
- Stale login-startup value absent after uninstall: passed

The current offline Sandbox bundle is:

`dist/store-sandbox/0.9.0-20260729-224426-f9972c65/DeveloperMount-0.9.0-offline-validation.wsb`

The `.wsb` configuration was generated with networking, clipboard, printer
redirection, and vGPU disabled. Windows Sandbox is not enabled on this host, so
the bundle was prepared and structurally verified but not launched.

## Malware scan

Microsoft Defender state during the scan:

- Antivirus enabled: yes
- Real-time protection enabled: yes
- Signature version: `1.455.406.0`
- Signature updated: 2026-07-29 11:27:32 local time
- Threat detections before scan: 0
- Threat detections after scanning the MSI and staged executables: 0
- New detections: 0

## Public URL state

Checked on 2026-07-29:

- Repository website: HTTP 200
- Support URL: HTTP 200
- Privacy policy URL: HTTP 404 because the local Store documents have not been
  committed and pushed
- Versioned installer URL: not yet supplied

## Remaining external gates

- Obtain a trusted Authenticode signing identity whose legal identity matches
  the Partner Center publisher.
- Reserve `Developer Mount` and verify the Partner Center developer account.
- Publish the privacy policy at a stable public HTTPS URL.
- Select final markets, pricing, discoverability, and complete the age-rating
  questionnaire.
- Keep a disposable TLS certification server and token online.
- Obtain Microsoft certification acceptance for the disclosed WHCP-signed
  WinFsp dependency.
- Repeat the exact-hash lifecycle on clean Windows 10 22H2 and Windows 11 hosts.
- Validate trusted signatures, timestamp, Defender, and SmartScreen on the exact
  signed MSI uploaded to its immutable versioned HTTPS URL.
