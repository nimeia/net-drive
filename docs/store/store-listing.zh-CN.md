# Microsoft Store 商店资料（简体中文）

## 产品名称

Developer Mount

## 短描述

将远程开发工作区安全挂载为 Windows 盘符，在资源管理器和常用编辑器中直接浏览、编辑并恢复连接。

## 描述

重要：Developer Mount 需要 WinFsp 2.1 或更高版本，以及一个可访问的 Developer Mount 服务器。安装前请确认你拥有服务器地址、远程工作区信息和有效认证令牌。

Developer Mount 是面向开发者和 IT 团队的 Windows 远程工作区客户端。它把远端文件系统挂载为熟悉的 Windows 盘符，让资源管理器、编辑器、终端和构建工具可以使用标准文件 API 访问远程项目。

清晰的连接向导会检查服务器、身份、TLS、WinFsp 和盘符状态。挂载后，工作区页面会集中显示连接健康、活动记录和恢复状态。当网络短暂中断时，客户端会尝试恢复会话、句柄与工作区监控，并把需要用户处理的问题明确显示出来。

Developer Mount 不包含广告和用户跟踪。认证令牌默认仅在当前运行期间保存在内存中，不会写入设置、活动记录或诊断导出。若开启「记住令牌」，令牌写入当前 Windows 用户的凭据管理器。

适合以下场景：

- 在 Windows 编辑器中使用远程开发目录；
- 让现有工具通过标准盘符访问远程工作区；
- 需要 TLS、认证、审计和重连能力的内部开发环境；
- 希望将连接检查、挂载、诊断和恢复集中在一个桌面控制中心。

## 主要功能

- 将远程工作区挂载为 Windows 盘符
- 支持浏览、保存、目录操作和工作区监控
- TLS 1.2+ 与令牌认证
- 连接、WinFsp、身份和盘符环境检查
- 自动重连与会话恢复
- 活动记录与不含令牌的诊断导出
- 只读挂载选项
- 简体中文 Windows 桌面界面

## 分类

开发人员工具

## 关键词

远程开发、远程工作区、文件系统、网络驱动器、盘符挂载、开发工具、WinFsp

## 系统要求

- Windows 10 22H2 或 Windows 11
- x64 处理器
- Microsoft Edge WebView2 Runtime
- WinFsp 2.1 或更高版本
- 可访问的 Developer Mount 服务器
- 网络连接和有效认证令牌

## 版本 0.9.0

首次 Microsoft Store 候选版本，包含工作区连接向导、真实 WinFsp 盘符挂载、活动记录、诊断、TLS 配置和恢复状态。

## 商店属性

- 语言：简体中文（zh-CN）
- 年龄分级建议：IARC 3+
- 定价建议：免费
- 市场：仅选择能够提供支持和满足当地软件分发要求的市场
- 产品网站：https://github.com/nimeia/net-drive
- 支持信息：https://github.com/nimeia/net-drive/issues
- 隐私政策：https://github.com/nimeia/net-drive/blob/main/docs/store/privacy-policy.zh-CN.md
- 版权：Copyright © 2026 nimeia
- 适用许可条款字段：Microsoft Standard Application License Terms
- 第三方组件：另受安装包内随附的第三方许可条款约束

## 截图顺序

1. 工作区总览与连接健康 — `01-workspace-overview-1600x900.png`
2. 活动与审计 — `02-activity-history-1600x900.png`
3. 系统诊断与恢复 — `03-system-health-1600x900.png`
4. 安全与 TLS 设置 — `04-security-settings-1600x900.png`
5. 添加工作区连接信息 — `05-guided-connection-1600x900.png`

## 商店图形

- 1:1 Box art：`app-tile-300.png`
- 2:3 Poster art：`poster-1440x2160.png`
- 可选 Hero：`hero-1920x1080.png`
