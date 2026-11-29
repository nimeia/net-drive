# Update Strategy

Developer Mount 0.9.0 uses a Store-listed MSI/EXE submission because its primary
function depends on the separately installed WinFsp file-system driver.

Microsoft Store does not automatically update existing installations delivered
through the MSI/EXE listing path. Version 0.9.0 therefore does not claim
automatic updates.

For each security or maintenance release:

1. increment `VERSION`;
2. publish a newly signed MSI at a new immutable HTTPS URL;
3. keep the stable MSI UpgradeCode;
4. submit the new URL, SHA-256, and release notes in Partner Center;
5. notify existing users through the support/release channel.

Before enabling in-app updates, implement and review a signed update manifest
with rollback protection, immutable download URLs, Authenticode verification,
SHA-256 verification, and an explicit user-controlled install action. Do not
download or execute an update solely from unsigned JSON or mutable web content.
