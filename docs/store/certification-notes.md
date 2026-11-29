# Microsoft Store Certification Notes

## Product overview

Developer Mount is a Windows desktop client that mounts a user-selected remote development workspace as a local drive letter. It uses the WHCP-signed WinFsp file-system driver and runs its own user-mode mount host.

## Required dependency disclosure

The product depends on WinFsp 2.1 or later. The installed WinFsp x64 driver is signed by:

`Microsoft Windows Hardware Compatibility Publisher`

WinFsp is required only to expose the remote workspace through the standard Windows file-system API. Developer Mount does not install an additional kernel driver of its own.

## Test environment

Replace the values below immediately before submission:

- Server: `CERTIFICATION_SERVER_HOST:PORT`
- TLS: enabled
- Workspace: `/certification`
- Token: `CERTIFICATION_TOKEN`
- Drive letter: any currently unused drive letter

The certification endpoint must remain online throughout certification. It should expose a disposable sample workspace and must not contain real customer or production data.

## Test steps

1. Install and start Developer Mount.
2. Select “添加工作区”.
3. Enter the server, workspace and token listed above.
4. Keep TLS certificate validation enabled.
5. Run the environment check.
6. Select an unused drive letter and mount.
7. Open the drive in File Explorer.
8. Create, rename, edit and delete a sample file.
9. Return to Developer Mount and safely unmount the workspace.

## Credentials and privacy

The token is retained in memory only for the current run. It is not saved to settings, activity logs or diagnostics. Diagnostic output may include the test server address and local paths but does not include the token.

## Elevation

Developer Mount itself runs as the interactive standard user and does not require elevation for normal operation. Installing the WinFsp dependency may display a Windows UAC prompt.

## Support

https://github.com/nimeia/net-drive/issues
