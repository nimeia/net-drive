# Windows Store Release Checklist

## Product and account

- [ ] Partner Center developer account is verified.
- [ ] `Developer Mount` product name is reserved.
- [ ] Publisher display name and legal identity match the signing certificate.
- [ ] Microsoft has accepted the disclosed WHCP-signed WinFsp dependency for certification.

## Release package

- [ ] `VERSION` contains the intended release version.
- [ ] `scripts/build-store.ps1 -RequireSignature` completes successfully.
- [ ] `DeveloperMount.exe`, `devmount-winfsp.exe` and the MSI have valid timestamped Authenticode signatures.
- [x] Unsigned local MSI silent install succeeds with `/qn /norestart`.
- [x] Unsigned local MSI silent uninstall succeeds.
- [x] Start menu shortcut works in local installer validation.
- [x] Local uninstall removes the application files, shortcut and stale login-startup value.
- [x] Local 0.8.9 → 0.9.0 major upgrade succeeds and downgrade is blocked.
- [ ] WinFsp and WebView2 prerequisites are available on the clean test machine.

## Product behavior

- [x] No default or test token is present in the production UI.
- [x] The app starts as a standard user in local installer validation.
- [x] A second launch activates the existing window in local installer validation.
- [x] Missing WinFsp, unreachable server, invalid token and invalid TLS certificate have actionable UI errors.
- [x] Closing the app invokes the mount manager shutdown path and safely unmounts an active workspace.
- [x] Diagnostics redact authentication tokens, including unexpected child-process output.

## Store listing

- [x] Description starts with the WinFsp and server dependency disclosure.
- [ ] Privacy policy URL is public.
- [x] Support URL is public and returned HTTP 200 on 2026-07-28.
- [x] Five final-frontend screenshots are prepared at 1600 × 900.
- [x] 300 × 300 app tile and optional 1920 × 1080 hero art are prepared.
- [x] Recommended 1440 × 2160 2:3 poster art is prepared.
- [x] Required applicable license terms and a complete Partner Center field map are prepared.
- [ ] Category, system requirements, supported language, pricing and markets are accurate.
- [ ] IARC questionnaire is completed accurately.

## Certification

- [ ] Certification server and disposable token are online.
- [ ] Certification notes contain working values and full test steps.
- [ ] `scripts/validate-partner-center.ps1` passes after all private placeholders are replaced.
- [x] WACK applicability reviewed: the CLI package workflow targets installed/appx packages, not this MSI; equivalent local PE security checks pass.
- [ ] Clean Windows 10 22H2 and Windows 11 install/upgrade/uninstall tests pass.
- [ ] Signed build passes `scripts/create-store-sandbox.ps1 -RequireSignature -Launch`.
- [x] Microsoft Defender reports zero detections for the unsigned local candidate.
- [ ] SmartScreen reputation and signature checks pass for the exact uploaded signed hash.
- [ ] Versioned HTTPS installer URL is immutable and publicly reachable.
- [ ] Existing-user update notification/release process is ready; Store MSI/EXE listings do not automatically update installed copies.
