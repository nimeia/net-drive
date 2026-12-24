# Iter 68 — 企业向收口

企业部署不引入云厂商 OAuth、网盘或多协议后端。令牌仍是自有服务端签发的 Developer Mount 凭证。

## 短期令牌与 SSO 换 token

服务端在 Hello 中声明 `token-exchange-v1`。客户端在 Auth 之前可以调用 `TokenExchange`：

| `grant_type` | 断言 | 用途 |
| --- | --- | --- |
| `bootstrap` | 长期 `auth_token` 或 `access_tokens[]` | 把安装/登记密钥换成短期挂载令牌 |
| `jwt-bearer` | 企业 IdP 签发的 HS256 JWT | 自有 SSO，不是 Google / Microsoft / GitHub OAuth |
| `client-certificate` | TLS 已校验的客户端证书 CN | 短期证书换 token |

签发令牌格式为 `dm1.<payload>.<hmac>`，默认 1 小时过期。配置：

```json
{
  "token_ttl_seconds": 3600,
  "sso_hmac_secret": "at-least-16-bytes",
  "require_exchanged_token": true,
  "tls_client_ca_file": "client-ca.pem"
}
```

- `require_exchanged_token`：Auth 拒绝直接使用 bootstrap 密钥，必须先换短期令牌。
- JWT 声明：`sub`、`exp`，可选 `read_only` / `role=ro`。
- 桌面客户端、WinFsp host 与会话恢复在服务器声明该能力时自动兑换。

## 静默安装与盘符策略

```powershell
pwsh -File .\scripts\silent-install.ps1 -Msi .\dist\store\DeveloperMount-0.9.0-x64.msi -AllowedDrives V,W,X -ForcedDrive V
```

等价于：

```text
msiexec /i DeveloperMount.msi /qn /norestart ALLOWEDDRIVES=VWX FORCEDDRIVE=V
```

属性写入 `HKCU\Software\nimeia\DeveloperMount`。组策略可覆盖为：

- `HKLM\SOFTWARE\Policies\nimeia\DeveloperMount\AllowedDrives`
- `HKLM\SOFTWARE\Policies\nimeia\DeveloperMount\ForcedDrive`

客户端在本机检查阶段拒绝策略外盘符（失败原因 `drive_policy`）。测试可用环境变量 `DEVMOUNT_ALLOWED_DRIVES` / `DEVMOUNT_FORCED_DRIVE`。
