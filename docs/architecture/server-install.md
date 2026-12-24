# 一条命令安装 Developer Mount 服务端

干净机器上用仓库里的安装脚本生成二进制、配置、令牌和健康检查 URL。

## Linux / macOS

```bash
./scripts/install-server.sh --layout ./dist/server-install --root /path/to/workspace
```

脚本写出：

- `devmount-server` 二进制
- `devmount.json`（含生成的 `auth_token`）
- `token.txt`
- `INSTALL.txt`（address / token / health_url）

启动：

```bash
./dist/server-install/devmount-server -config ./dist/server-install/devmount.json -view log
```

健康检查：`http://127.0.0.1:17891/healthz`

systemd 示例见 `INSTALL.txt`。

## Windows

```powershell
pwsh -File .\scripts\install-server.ps1 -Layout .\dist\server-install -Root C:\workspace
```

nssm / Windows 服务示例见生成的 `INSTALL.txt`。

## 只读协作者

在 `devmount.json` 增加 `access_tokens`：

```json
{
  "access_tokens": [
    { "token": "a-16-byte-or-longer-token", "principal": "reviewer", "read_only": true }
  ]
}
```

主 `auth_token` 仍是读写开发者。只读令牌不能 Create。`/status` 的 `mounts` 列出谁挂了哪个根路径。

## 企业向收口

短期令牌、企业 JWT / 客户端证书兑换、静默 MSI 与盘符策略见 `docs/architecture/enterprise.md`。
