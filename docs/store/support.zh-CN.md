# Developer Mount 支持

Developer Mount 将用户指定的远程开发工作区挂载为 Windows 盘符。

## 系统要求

- Windows 10 22H2 或 Windows 11，64 位；
- Microsoft Edge WebView2 Runtime；
- WinFsp 2.1 或更高版本；
- 可访问的 Developer Mount 服务器；
- 服务器地址、远程工作区信息和有效认证令牌。

## 常见问题

### 未检测到 WinFsp

请安装受支持的 WinFsp 版本后重新启动 Developer Mount。应用使用 WinFsp 的已签名文件系统驱动提供盘符挂载。

官方版本页面：https://winfsp.dev/rel/

### 服务器无法连接

确认服务器地址使用 `host:port` 格式，并检查 Windows 防火墙、VPN、代理和服务器监听地址。

### 身份验证失败

认证令牌默认不会写入设置文件。若开启「记住令牌」，令牌保存在 Windows 凭据管理器；关闭后应用删除已保存的令牌。请向服务器管理员获取新的有效令牌，并在“添加工作区”中重新输入。

### TLS 验证失败

检查服务器证书有效期、证书主机名和 CA 证书路径。生产环境不建议关闭 TLS 证书验证。

### 盘符不可用

选择没有被本地磁盘、网络驱动器或其他挂载程序占用的盘符。

### 如何导出诊断

打开“诊断”，运行检查后选择“复制诊断信息”或导出诊断文件。导出内容不包含认证令牌，但可能包含服务器地址、本机路径和错误信息，请在公开分享前检查。

## 获取帮助

请在以下页面提交问题，并附上应用版本、Windows 版本、复现步骤和已脱敏的诊断信息：

https://github.com/nimeia/net-drive/issues

安全问题请不要在公开 Issue 中包含认证令牌、私钥、真实工作区内容或其他敏感数据。
疑似安全漏洞请优先通过 GitHub 的私密安全报告入口提交：

https://github.com/nimeia/net-drive/security/advisories/new
