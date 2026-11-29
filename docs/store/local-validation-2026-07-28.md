# Local Store Installer Validation — 2026-07-28

## Candidate

- Product: Developer Mount
- Version: 0.9.0
- Architecture: x64
- Package: `DeveloperMount-0.9.0-x64.msi`
- SHA-256: `cce77e906994a0411ce2cd34dc53fd891f6aeaf4a6f271f5d2835b98fc115faa`
- Package type: per-user MSI
- Test host: Windows x64
- Signing status: unsigned local engineering candidate

This record validates installer mechanics only. Microsoft Store submission still
requires the same tests to pass on the final, timestamp-signed artifact and on
clean Windows 10 22H2 and Windows 11 machines.

## Build

- WiX build: passed
- WiX warnings: 0
- WiX errors: 0
- MSI package generated: passed
- SHA-256 sidecar generated: passed
- Release JSON manifest generated: passed
- Third-party license bundle generated and installed: passed
- Production binaries stripped of Go/DWARF debug data: passed
- AMD64 PE format: passed
- ASLR, high-entropy ASLR, and DEP/NX flags: passed
- No writable executable PE section: passed
- Microsoft Defender custom scan of MSI and staged binaries: passed
- Defender threat detections for the scanned Store paths: 0
- Private signing-key files in source/release scope: 0
- Hard-coded production authentication-token matches: 0
- `-RequireSignature` rejects an unsigned executable: passed
- Local untrusted-certificate smoke test signs both EXEs and the MSI: passed
- RFC 3161 timestamp certificate embedded in all three signed test copies: passed
- Test PFX, signed copies, and current-user certificate removed afterward: passed
- Partner Center validator rejects unresolved download/certification placeholders: passed
- application shutdown terminates the active mount process and reaches `unmounted`: passed
- diagnostics redact authentication tokens from workspace state and captured child-process output: passed
- exact rebuilt MSI silent install, hidden launch, single-instance, running-process uninstall, and residue checks: passed
- offline Windows Sandbox package structure, read-only bundle mapping, disabled networking, copied MSI hash, and runner presence: passed
- final sandbox signature gate rejects the unsigned engineering MSI: passed
- Partner Center private-draft finalizer syntax, exact-hash population, placeholder removal, and offline validation smoke test: passed
- Existing ZIP release pipeline still builds and its SHA-256 sidecar matches: passed
- ZIP includes desktop executable and third-party license bundle: passed

## Silent install

Command shape:

```powershell
msiexec.exe /i DeveloperMount-0.9.0-x64.msi /qn /norestart /L*v install-test.log
```

Results:

- Exit code: 0
- Installed under `%LOCALAPPDATA%\Programs\Developer Mount`: passed
- `DeveloperMount.exe` installed: passed
- `devmount-winfsp.exe` installed: passed
- Third-party notices installed: passed
- Start menu shortcut created: passed
- Shortcut target resolves to installed `DeveloperMount.exe`: passed
- Add/Remove Programs version is 0.9.0: passed
- Executable file and product versions are 0.9.0.0: passed

## Application launch

- Standard-user launch: passed
- First process remained running after startup: passed
- Second launch exited and activated the existing instance: passed
- Installed instance count after second launch: 1
- Graceful window close: passed
- Process exited after graceful close: passed

## Silent uninstall and residue

Before uninstall, the `DeveloperMount` login-startup value was deliberately set
to the installed executable to exercise cleanup.

Command shape:

```powershell
msiexec.exe /x DeveloperMount-0.9.0-x64.msi /qn /norestart /L*v uninstall-test.log
```

Results:

- Exit code: 0
- Install folder removed: passed
- Start menu folder and shortcut removed: passed
- Login-startup registry value removed: passed
- Add/Remove Programs registration removed: passed
- Running application process count after uninstall: 0
- Silent uninstall while the desktop process is running closes it and removes the install folder: passed
- First launch reconciles the MSI-owned login-startup value with the persisted preference: passed

The install, launch, single-instance, uninstall, shortcut, and residue checks
were repeated after the diagnostic-redaction change and production symbol
stripping against the exact SHA-256 recorded above.

## Upgrade and downgrade

- Test package 0.8.9 installed silently: exit code 0
- 0.8.9 upgraded in place to 0.9.0: exit code 0
- Add/Remove Programs contained one 0.9.0 product after upgrade: passed
- Attempted 0.9.0 → 0.8.9 downgrade: blocked with MSI exit code 1603
- Installed version remained 0.9.0 after the downgrade attempt: passed
- Uninstall after upgrade removed the product registration: passed

## Remaining certification checks

- Repeat all tests with the final trusted, timestamp-signed MSI.
- Validate on clean Windows 10 22H2 and Windows 11 virtual machines.
- Run Defender, SmartScreen reputation, and certification checks on the exact
  uploaded hash.
- Confirm WinFsp and WebView2 prerequisite behavior on clean hosts.
- Execute the prepared `.wsb` package after an administrator enables Windows
  Sandbox; the current host has a running hypervisor but no
  `WindowsSandbox.exe`.
