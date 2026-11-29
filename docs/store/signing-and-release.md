# Windows Store Signing and Release

## Required external setup

The Microsoft Store release workflow requires:

- a trusted Windows Authenticode code-signing identity;
- a certificate subject/publisher name that matches the Partner Center identity;
- a GitHub environment named `microsoft-store`;
- repository environment variable `WINDOWS_PUBLISHER`;
- secrets `WINDOWS_SIGNING_PFX_BASE64` and `WINDOWS_SIGNING_PFX_PASSWORD`
  when an exportable PFX is used.

Do not add a PFX, password, private key, signing token, or decoded certificate to
the repository or release artifact.

If the publisher uses hardware-backed or cloud signing instead of an exportable
PFX, replace only the signing step in `store-release.yml`. Keep the existing
post-signature verification and `-RequireSignature` gate.

## Local signed build

```powershell
.\scripts\build-store.ps1 `
  -Version 0.9.0 `
  -Publisher "publisher legal name" `
  -PfxPath C:\secure\developer-mount-signing.pfx `
  -PfxPassword $env:WINDOWS_SIGNING_PFX_PASSWORD `
  -RequireSignature
```

The release gate fails unless `DeveloperMount.exe`, `devmount-winfsp.exe`, and
the MSI all have valid timestamped Authenticode signatures.

Without `-SkipTests`, the Store build also runs the full Go test/vet suite,
`govulncheck`, the npm security audit against the official registry, and the
desktop UI worker tests before compiling or signing release artifacts.

## CI release

Push a matching version tag such as `v0.9.0`, or run the `store-release`
workflow manually with version `0.9.0`. The requested version must match the
repository `VERSION` file.

The workflow produces:

- `DeveloperMount-0.9.0-x64.msi`
- `DeveloperMount-0.9.0-x64.msi.sha256`
- `DeveloperMount-0.9.0-x64.release.json`
- `DeveloperMount-0.9.0-partner-center.json`

The Partner Center JSON contains the exact package hash but intentionally keeps
the download host and certification credentials as placeholders.

## Public installer URL

Upload the exact signed MSI to an immutable, versioned HTTPS location. Do not
replace a file at a previously submitted URL. After upload:

1. download the file from its public URL;
2. recompute SHA-256 and compare it with the release sidecar;
3. verify the Authenticode signature and timestamp;
4. confirm anonymous access and HTTP range requests;
5. replace `DOWNLOAD_HOST` in the Partner Center draft.

After replacing all download and certification placeholders, validate the
private submission draft without printing its token:

```powershell
.\scripts\validate-partner-center.ps1 `
  -SubmissionPath .\dist\store\DeveloperMount-0.9.0-partner-center.json
```

The unsigned local engineering MSI under `dist/store` is not eligible for Store
submission.

To populate the private submission draft without manually editing credentials
or hashes, use `scripts/finalize-partner-center.ps1`. The complete command and
required publisher inputs are documented in
`docs/store/external-release-handoff.md`.

The finalizer requires at least one publisher-selected market and refuses
unsigned MSI/PE artifacts by default. `-AllowUnsignedEngineeringDraft` exists
only for offline script testing and must never be used for a Store submission.

## Safe local signing smoke test

To test the complete Authenticode and timestamping path without trusting a test
root certificate:

```powershell
.\scripts\test-signing-pipeline.ps1
```

The script uses a one-day, current-user test certificate, signs copies under
`dist`, confirms that signer and timestamp certificates are embedded, and
removes the certificate, PFX, and signed copies in a `finally` block. It never
adds the test certificate to Trusted Root or Trusted Publishers and does not
make the output eligible for release.
