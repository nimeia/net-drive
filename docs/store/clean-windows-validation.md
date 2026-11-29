# Clean Windows Validation

Developer Mount includes a Windows Sandbox harness for repeatable, offline
installer checks on a disposable Windows environment.

## Create a local engineering sandbox

```powershell
.\scripts\create-store-sandbox.ps1 -Version 0.9.0
```

The generated `.wsb` file and result directory are placed under
`dist/store-sandbox`. Double-click the `.wsb` file to run the test.

The sandbox has networking, clipboard, printer redirection, and vGPU disabled.
It verifies the MSI hash, silent installation, installed files, versions,
shortcut, license bundle, optional launch/single-instance behavior when
WebView2 is present, silent uninstall, and residue cleanup.

## Final signed release gate

```powershell
.\scripts\create-store-sandbox.ps1 `
  -Version 0.9.0 `
  -RequireSignature `
  -Launch
```

`-RequireSignature` refuses to create the final validation package unless the
MSI has a valid trusted Authenticode signature. The sandbox also validates the
installed EXE signatures.

Results are written to the mapped host `results/result.json`, together with MSI
install and uninstall logs. Keep the results for the exact uploaded SHA-256.

Windows Sandbox is an additional disposable-host check. Final certification
still requires clean Windows 10 22H2 and Windows 11 validation environments
that include the declared WebView2 and WinFsp prerequisites.
