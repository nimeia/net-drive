# Microsoft Store External Release Handoff

## Current engineering candidate

- Version: `0.9.0`
- Package: `dist/store/DeveloperMount-0.9.0-x64.msi`
- Unsigned SHA-256:
  `4f4d567a1fbb86f77ff73a13c642b7f38a18ab32f26d0dbe95a789a20329b681`
- Status: locally validated engineering candidate; not eligible for submission

Signing changes the MSI hash. Treat the final trusted, timestamp-signed MSI and
its new SHA-256 as the only submission candidate.

## Inputs that must come from the publisher

1. A verified Partner Center developer account, reserved product name, publisher
   display name, and matching legal identity.
2. A trusted Authenticode signing identity, supplied either through a protected
   PFX or an approved hardware/cloud signing service.
3. An immutable, versioned public HTTPS location for the final signed MSI.
4. A public certification server, TLS certificate, disposable workspace, and
   temporary test token that remain available during certification.
5. Final Store choices for markets, pricing, category, supported language,
   system requirements, and the IARC questionnaire.
6. Microsoft certification acceptance of the disclosed WHCP-signed WinFsp
   dependency.
7. Clean Windows 10 22H2 and Windows 11 test environments. Windows Sandbox is
   not enabled on the current development machine and requires an administrator
   to enable the Windows optional feature.

## Public URL state checked on 2026-07-29

- Repository website: public, HTTP 200
- Support URL (`https://github.com/nimeia/net-drive/issues`): public, HTTP 200
- Privacy policy URL: HTTP 404 because `docs/store/privacy-policy.zh-CN.md`
  has not yet been committed and pushed

The current worktree contains extensive existing local changes. Publish the
privacy and support documents through a deliberate reviewed commit; do not
publish the working tree wholesale.

## Final release sequence

1. Build and sign the exact release:

   ```powershell
   .\scripts\build-store.ps1 `
     -Version 0.9.0 `
     -Publisher "PARTNER CENTER PUBLISHER" `
     -PfxPath C:\secure\developer-mount-signing.pfx `
     -PfxPassword $env:WINDOWS_SIGNING_PFX_PASSWORD `
     -RequireSignature
   ```

2. Run the signed artifact and disposable-host gates:

   ```powershell
   .\scripts\test-store-artifacts.ps1 -Version 0.9.0 -RequireSignature
   .\scripts\create-store-sandbox.ps1 -Version 0.9.0 -RequireSignature -Launch
   ```

3. Upload that exact MSI to its immutable HTTPS URL. Download it again and
   compare its SHA-256 and Authenticode timestamp with the local release.

4. Keep the certification token outside the repository, then create the private
   Partner Center draft:

   ```powershell
   $env:DEVMOUNT_CERTIFICATION_TOKEN = "temporary disposable token"
   .\scripts\finalize-partner-center.ps1 `
     -Publisher "PARTNER CENTER PUBLISHER" `
     -InstallerUrl "https://downloads.example/developer-mount/0.9.0/DeveloperMount-0.9.0-x64.msi" `
     -CertificationServer "certification.example:17890" `
     -Markets "PUBLISHER-SELECTED-MARKET"
   Remove-Item Env:\DEVMOUNT_CERTIFICATION_TOKEN
   ```

   The generated private JSON remains under ignored `dist/store`. The script
   rejects unsigned artifacts and validates the exact downloaded MSI hash,
   public URLs, submission fields, selected markets, and unresolved placeholders
   without printing the token.

5. Retest the downloaded hash on clean Windows 10 22H2 and Windows 11, including
   WinFsp/WebView2 prerequisites, File Explorer file operations, safe unmount,
   upgrade, uninstall, Defender, and SmartScreen.

6. Complete the Partner Center listing, upload the prepared artwork and five
   screenshots, submit the private JSON values, and retain the validation logs
   for the uploaded hash.
