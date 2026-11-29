# Partner Center 提交字段映射

核对日期：2026 年 7 月 29 日

本文件把仓库中的发布资料映射到 Microsoft Partner Center 的 MSI/EXE
提交页面。除明确标为“发布者确认”的项目外，其余内容已经按 Developer
Mount 0.9.0 的实际功能填写。

## 产品与可用性

| Partner Center 字段 | 建议值 | 状态 |
| --- | --- | --- |
| 产品类型 | EXE 或 MSI 应用 → MSI | 已确定 |
| 产品名称 | Developer Mount | 需要在账号中保留 |
| 市场 | 仅选择能够持续提供支持并满足当地分发要求的市场 | 发布者确认 |
| 可发现性 | 在 Microsoft Store 中可用 | 建议值，发布者确认 |
| 定价 | 免费 | 建议值，发布者确认 |
| 免费试用 | 不适用 | 已确定 |
| 设备系列 | PC | 已确定 |

产品名称在 Partner Center 中必须唯一。名称保留通常最多保持三个月，未在
期限内提交时可能被释放。

## 属性与声明

| Partner Center 字段 | 填写值 | 依据 |
| --- | --- | --- |
| 分类 | 开发人员工具 / Developer tools | 产品定位 |
| 是否访问、收集或传输个人信息 | 是 | Win32 产品和远程文件访问 |
| 隐私政策 | `docs/store/privacy-policy.zh-CN.md` 对应的公开 HTTPS URL | 必填 |
| 网站 | `https://github.com/nimeia/net-drive` | 推荐 |
| 支持 | `https://github.com/nimeia/net-drive/issues` | 推荐 |
| 依赖非 Microsoft 驱动程序或 NT 服务 | 是 | 依赖 WHCP 签名的 WinFsp |
| 已按无障碍指南测试 | 否 | 尚无正式无障碍符合性测试记录 |
| 支持笔和墨迹 | 否 | 产品不需要 |

认证说明必须粘贴 `docs/store/certification-notes.md` 的内容，并保留 WinFsp
依赖披露。不要把“已按无障碍指南测试”勾选为“是”，除非发布前完成并留存
正式的键盘、屏幕阅读器、对比度和缩放验证记录。

## 系统要求

- Windows 10 22H2（内部版本 19045）或 Windows 11；
- x64 处理器；
- Microsoft Edge WebView2 Runtime；
- WinFsp 2.1 或更高版本；
- 可访问的 Developer Mount 服务器、网络连接和有效认证令牌。

安装包本身会在不受支持的 Windows 版本上阻止安装。WinFsp、WebView2 和
Developer Mount 服务器不打包在 MSI 中，因此必须在描述首段和认证说明中
披露。

## 年龄分级问卷

问卷必须由发布者在 Partner Center 中完成。按 0.9.0 当前实现，建议使用
以下事实核对每一道实际显示的问题：

- 产品不是游戏；
- 产品不包含暴力、性、裸露、恐怖、赌博、毒品、粗俗语言或仇恨内容；
- 产品不包含广告、购买、订阅、战利品箱或虚拟货币；
- 产品不提供聊天、社交发布、公开用户资料或面向公众的用户生成内容服务；
- 产品只访问用户明确配置的私有远程工作区，不提供不受限制的网页浏览；
- 产品不共享精确位置，也不面向儿童；
- 产品不包含实时生成式 AI 功能。

如果 Partner Center 对“远程工作区中的用户文件”是否属于用户生成内容的
表述与上述不同，应按页面文字从严回答，并让系统据此计算分级。不要手工
填写“3+”来替代问卷结果。

## 安装包

| 字段 | 值 |
| --- | --- |
| 类型 | MSI |
| 架构 | x64 |
| 语言 | 简体中文（zh-CN） |
| URL | 最终签名 MSI 的版本化、不可变、公开 HTTPS 直链 |
| 静默参数 | `/qn /norestart` |

上传 URL 必须直接返回离线 MSI，不能返回 HTML、重定向到需要登录的页面，
也不能是下载器。提交后不得替换该 URL 对应的二进制。每个新版本使用新的
版本路径和新 URL。

最终 MSI、`DeveloperMount.exe` 和 `devmount-winfsp.exe` 都必须带有受信任
CA 链和时间戳的 Authenticode 签名。

## 简体中文商店资料

- 描述、短描述、功能、关键词和版本说明：
  `docs/store/store-listing.zh-CN.md`
- 1:1 Box art：`assets/branding/store/app-tile-300.png`
- 2:3 Poster art：`assets/branding/store/poster-1440x2160.png`
- 截图：`assets/branding/store/screenshots/` 中编号 01–05 的 PNG
- 适用许可条款：`Microsoft Standard Application License Terms`
- 版权：`Copyright © 2026 nimeia`

首次提交的“此版本新增内容”应留空；0.9.0 的说明可保留为内部发布记录。
后续更新时再把实际变更填入该字段。

## 认证环境

提交期间必须保持一个使用有效 TLS 证书的临时服务器在线，提供一次性测试
工作区和令牌。工作区不得包含真实客户或生产数据，且必须允许认证人员执行
创建、重命名、编辑、删除和安全卸载测试。

最终私有草稿应使用以下命令生成；命令会拒绝未签名工件、未填写市场、哈希
不一致和公开 URL 不可用：

```powershell
$env:DEVMOUNT_CERTIFICATION_TOKEN = "temporary disposable token"
.\scripts\finalize-partner-center.ps1 `
  -Publisher "PARTNER CENTER PUBLISHER" `
  -InstallerUrl "https://downloads.example/developer-mount/0.9.0/DeveloperMount-0.9.0-x64.msi" `
  -CertificationServer "certification.example:17890" `
  -Markets "PUBLISHER-SELECTED-MARKET"
Remove-Item Env:\DEVMOUNT_CERTIFICATION_TOKEN
```

## 官方依据

- Microsoft Store Policies：
  https://learn.microsoft.com/windows/apps/publish/store-policies
- MSI/EXE 安装包要求：
  https://learn.microsoft.com/windows/apps/publish/publish-your-app/msi/app-package-requirements
- MSI/EXE 提交字段：
  https://learn.microsoft.com/windows/apps/publish/publish-your-app/msi/create-app-submission
- MSI/EXE 安装包页面：
  https://learn.microsoft.com/windows/apps/publish/publish-your-app/msi/upload-app-packages
- 商店资料与图片：
  https://learn.microsoft.com/windows/apps/publish/publish-your-app/msi/screenshots-and-images
- 隐私政策与支持信息：
  https://learn.microsoft.com/windows/apps/publish/publish-your-app/msi/support-info
- MSI/EXE 更新方式：
  https://learn.microsoft.com/windows/apps/publish/publish-your-app/msi/publish-update-to-your-app-on-store
