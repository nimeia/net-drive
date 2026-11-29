# WinFsp Store Dependency Record

Developer Mount requires WinFsp to expose a remote workspace as a Windows drive letter.

## Technical role

- WinFsp supplies the Windows file-system driver and user-mode FUSE interface.
- Developer Mount ships its own `devmount-winfsp.exe` user-mode host.
- Developer Mount does not ship a custom kernel driver.
- Normal mount operations run as the interactive user.

## Verified local evidence

The x64 WinFsp driver installed during release preparation reported:

- Authenticode status: `Valid`
- Signer: `Microsoft Windows Hardware Compatibility Publisher`
- Issuer: `Microsoft Windows Third Party Component CA 2014`
- Service start mode: `Manual`

This evidence supports, but does not replace, Microsoft Store's case-by-case review of a dependency on a non-Microsoft driver or NT service.

## Submission disclosure

The following must be included in Partner Center certification notes:

> Developer Mount depends on WinFsp 2.1 or later to provide its primary drive-mounting function. WinFsp's x64 driver is signed by Microsoft Windows Hardware Compatibility Publisher. Developer Mount does not install a custom kernel driver and uses WinFsp only through its documented user-mode file-system API.

The first paragraph of every Store listing must also disclose the WinFsp and Developer Mount server requirements.

## Distribution and licensing gate

Do not redistribute the WinFsp MSI inside the Developer Mount installer until the publisher has confirmed that its chosen WinFsp license permits the intended Store distribution. WinFsp is available under GPLv3 with a special exception for qualifying free/open-source software, and a commercial license is also offered by its publisher.
