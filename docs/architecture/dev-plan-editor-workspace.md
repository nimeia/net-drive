# Developer Mount 开发计划：编辑器工作区挂载

日期：2026-12-23  
范围：从当前 0.9 可写盘符客户端出发，把产品做成「Windows 上任意本地工具都能用的远程开发工作区」。  
非范围：网盘映射、对象存储、通用多协议云盘。

## 定位

把一台已经在跑 Developer Mount 服务端的远程工作区，挂成本机盘符。Explorer、编辑器、Git、终端和构建工具走标准文件 API。性能和语义按编辑器保存路径、Git 状态、文件监视来设计。

不做第二个 RaiDrive / NetDrive / ExpanDrive。那些产品的竞争力来自「30 家云盘 + SFTP + WebDAV」。这条路和编辑器工作区无关，明确放弃。

## 明确不做

下列能力不进入本计划，后续讨论也默认拒绝：

- Google Drive、OneDrive、SharePoint、Dropbox、Box、MEGA、pCloud 等消费级网盘
- S3 / OSS / COS / B2 / Azure Blob 等对象存储当盘符
- 把任意 SFTP / FTP / WebDAV / SMB 主机当通用网盘挂载
- Windows Cloud Files 占位符、OneDrive 式「始终保留此设备」作为主形态
- 分享链接、公开网盘、团队云盘下发、移动端
- 多云账号管理、OAuth 云厂商登录

允许保留、且不算网盘的能力：

- 自有协议 + 自有服务端（唯一挂载路径）
- TCP / UDP / relay，用来到达自己的工作区，不是用来连公有云
- 以后如有需要，SSH 只做到达自有服务端的隧道，不把 SFTP 当文件系统协议卖

## 当前基线

已经具备：

- 控制 / 元数据 / 数据 / 事件 / 恢复协议
- 可写保存路径（create / write / flush / truncate / rename / delete-on-close）
- 元数据缓存、目录快照、小文件缓存、热目录预取、工作区 profile（含 `node_modules` 等忽略目录）
- journal 拉取式 watch、会话恢复、句柄恢复
- 调度器 TCP → UDP → relay
- WinFsp 真实盘符（Cgofuse 可写 host）、桌面控制中心、诊断导出
- TLS、令牌、审计、只读挂载选项

文档写明仍未闭合：

- 完整 Windows 文件语义、lease / oplock
- 推送式 watch
- 未确认写入回放
- dispatcher-v1 写回调仍是显式只读拒绝（真实可写走 Cgofuse host）
- Git 合同覆盖 shipped mount/client 路径；真实盘符在设置 `DEVMOUNT_TEST_DRIVE` 时补跑
- 令牌默认只在内存；可选写入 Windows 凭据管理器
- 进程退出后没有 CSC 那种离线层；已打开文件可走有限 local-first

## 原则

1. 每一轮必须有「编辑器或 Git 在真实盘符上」的验收，不能只停在协议单测。
2. 先把现有盘做对，再加模式。写回缓存、本地盘外观、watch、凭据，都服务于同一条挂载路径。
3. 同步镜像（Mutagen 式）只作为弱网档，默认仍是同一份远程文件。
4. 不引入第二种存储后端。

## 阶段总览

| 阶段 | 迭代 | 目标 | 对竞争力的作用 |
| --- | --- | --- | --- |
| A 保存路径 | 51–54 | 编辑器存盘在盘上稳定、可测 | 打过 SSHFS / rclone 默认挂载 |
| B Git 与监视 | 55–57 | `git status` / FSMonitor / 编辑器 reload 可用 | 开发者不会立刻逃去 Remote SSH |
| C 日常可用性 | 58–60 | 凭据、自动挂载、断线后盘还在 | 达到商用挂载软件的桌面基线 |
| D 工作区感知 | 61–63 | 大仓库、忽略目录、热路径产品化 | 拉开和通用 SFTP 盘的差距 |
| E 弱网档 | 64–65 | 高延迟下保存仍立刻返回 | 打过纯挂载，不必做成网盘同步 |
| F 交付 | 66–68 | 一条命令装服务端、CLI、团队令牌 | 降低冷启动，仍然不是网盘 |

Iter 44/45/47/48 里未跑完的 soak / regression 回填，穿插在 A 阶段做掉，不另开产品方向。

---

## 阶段 A — 编辑器保存路径（Iter 51–54）

没有这一阶段，后面的 Git 和 watch 都没有意义。rclone 的底线是：没有 write-back，很多应用只能顺序写。

### Iter 51 — 真实盘符编辑器保存合同

目标：把「VS Code / 记事本式保存」变成自动化合同，而不是手工 smoke。

工作：

- [x] metadata backend + integration 客户端合同：临时文件写入 + rename 替换；覆盖保存 + truncate；写句柄打开时再开读句柄
- 在 Windows 主机（或 WinFsp 可用的 CI）增加盘符级合同：
  - 新建文件、覆盖保存
  - 临时文件写入 + rename 替换（编辑器原子保存）
  - truncate、保持 mtime/ctime 可被 Git 识别
  - 同一文件被编辑器打开时，另一个句柄只读
- 明确 Cgofuse host 为产品写路径；dispatcher-v1 写拒绝保持为内部脚手架，不在 UI 暴露成「可写」。
- 失败用例进 `dist/` 风格报告，和现有 Explorer smoke 清单对齐。

验收：记事本和 VS Code 各保存一次源文件，磁盘与远端内容一致；rename 替换不丢文件、不残留 `.tmp`。

### Iter 52 — 写回缓存（vfs writes 档）

目标：保存对应用立刻完成，数据在后台刷到远端。

工作：

- [x] 客户端打开写文件时，内容先落本地 cache 目录（`Options.WritebackDir`，产品路径默认 `%LOCALAPPDATA%/DeveloperMount/writeback`）
- [x] close / flush 成功即对应用返回成功；后台 upload，失败进活动页和诊断
- [x] 读同一路径命中未刷出的本地副本
- [x] 未确认写入仍然不在重连时盲目回放；缓存文件带 generation（NodeID+Size+ModTime），重连后校验远端版本再决定上传或标冲突
- [x] 活动页增加「待上传 / 上传失败」条目

验收：断开服务端后，已打开文件的保存不让编辑器报盘符丢失（或明确进入「待同步」而不是数据消失）；重连后内容到达远端。进程被杀时，未刷出文件在下次挂载可恢复或明确标为冲突。

不做：按文件夹「始终保留」的网盘语义、Explorer 云图标。

### Iter 53 — 本地盘外观

目标：对拒绝网络路径的工具呈现为本地卷。

工作：

- [x] 挂载默认走 `WinFsp.Disk`；设置里可切到网络卷（给需要 MUP/UNC 的场景）
- [x] 确认 `GetVolumeInfo` 的 `FILE_DEVICE_DISK` / 非远程标记与 Explorer「磁盘类型」一致
- [x] 合同：从盘符路径启动 `git`、打开 VS Code `file://`、拒绝 `\\server\share` 的工具能写入

验收：资源管理器属性显示本地磁盘；至少一种「拒绝网络盘」的开发工具能在该盘保存。

### Iter 54 — 共享访问与刷新语义

目标：编辑器保存时 Git/LSP 同时 stat 同一文件不炸。

工作：

- [x] 补齐 share 模式：读共享、写共享、删除共享与 Windows 常见编辑器组合
- [x] flush 后 getattr 立即看到新 size/mtime
- [x] 目录项在 rename 替换后失效，不返回旧名

验收：保存瞬间并行 `git status` 和 `GetFileAttributes` 不返回 sharing violation 或旧长度。

---

## 阶段 B — Git 与文件监视（Iter 55–57）

状态：已交付。

### Iter 55 — Git 盘符合同

目标：本机 Git for Windows 在挂载盘上对中小型仓库可用。

工作：

- 合同矩阵（真实盘符，禁止只打协议层）：
  - `git init` / `git clone` 到盘上（覆盖 SSHFS 上 `EPERM` vs `EEXIST` 那类 mkdir 错误）
  - `git add` / `commit` / `status` / `diff`
  - 大小写、可执行位、只读文件、空目录
- `.git` 走热路径：getattr 批量、index 小文件缓存
- 文档写清：Git 在**这一台 Windows 客户端**跑，远端不跑 Git。这是和 Remote SSH 的差异，也是必须自己保证正确性的原因。

验收：~1000 文件的 Git 仓库在盘上 `git status` 可在可接受时间内完成（先记录基线，再设门禁）；`git init` 不再因错误码失败。

### Iter 56 — 推送式 watch

目标：替换「只能靠拉 journal」作为编辑器感知变更的主路径。

工作：

- 协议增加可选 push channel（或在现有 events 上允许 server push），journal 拉取保留为兼容和 resync
- WinFsp 目录变更通知覆盖：本客户端写入、远端/其他机器写入、overflow → 清缓存 + 通知
- 遵守 `ReadDirectoryChangesW` 远程 64KB 缓冲区限制；本地盘外观下按本地卷发通知，避免走「远程盘 64KB」那条失败路径
- overflow 时 UI 显示「监视降级，正在重建」

验收：在另一台机器改工作区文件，本机 VS Code 在数秒内 reload；本机保存后 Git 装饰器更新，不必手动刷新。

### Iter 57 — FSMonitor 与编辑器监视

目标：Git FSMonitor 和 VS Code watcher 走通 WinFsp 通知。

工作：

- 针对 `ReadDirectoryChangesW` 的合同（含子目录、删除、重命名）
- 大目录 overflow 行为与 `.gitignore` 目录（见阶段 D）联调
- 诊断页增加 watch 健康：最后事件时间、overflow 次数、journal 落后序列号

验收：Git `core.fsmonitor` 在盘上不持续 fallback 到全量扫描；VS Code 在盘上打开仓库能自动发现新文件。

---

## 阶段 C — 日常能用（Iter 58–60）

状态：已交付。

### Iter 58 — 凭据与自动挂载

目标：关掉窗口再开，盘还能回来，不必每次粘令牌。

工作：

- 令牌写入 Windows Credential Manager（DPAPI），设置里可关「记住令牌」
- 登录后自动挂载上次工作区；失败有明确原因（WinFsp / 网络 / 令牌）
- 托盘启动、开机启动（当前用户，不先做系统服务）

验收：重启应用后无需手工输入令牌即可挂载；取消记住后令牌不落盘。

商店隐私文案需同步：默认改为可选保存凭据，而不是「永不写入」。

### Iter 59 — 重连时卷不消失

目标：网络闪断时 Explorer/编辑器看到短暂忙，而不是盘符没了。

工作：

- 断线后保持 WinFsp 卷在线，I/O 进入排队/超时，而不是立刻拆 host
- 现有 session resume / handle recover 在卷仍在线时完成
- 超过阈值再卸载并通知「需要重新挂载」
- 诊断记录 stall 时长、恢复成功/失败

验收：拔网 5 秒再插回，已打开的编辑器文件可继续保存；不出现「驱动器不存在」。

不做：SMB CSC 那种长时间离线编辑整个树（放到阶段 E 的有限 local-first）。

### Iter 60 — CLI

目标：脚本和排障不绑 GUI。

工作：

- `devmount status | mount | unmount | logs`
- 与现有 `devmount-winfsp -op` 对齐，避免两套入口
- 非零退出码映射到现有错误码

验收：无界面会话下可挂载、查询、卸载。

---

## 阶段 D — 工作区感知（Iter 61–63）

状态：已交付。

服务端已有 `workspaceProfile`（热目录、忽略 `node_modules` 等）。这一阶段把它从预取提示做成产品行为。

### Iter 61 — 忽略目录产品化

工作：

- watch / 预取 / 目录枚举加速对忽略目录降级（不递归 watch `node_modules`）
- 读取工作区 `.gitignore` 作为补充，不覆盖用户强制热目录
- 设置页可查看推断出的 profile，可手动加忽略

验收：十万级 `node_modules` 的仓库，打开 `src/` 和保存源文件不被枚举拖死。

### Iter 62 — `.git` 元数据策略

工作：

- `.git/index`、`HEAD`、`refs` 小文件常驻客户端缓存，失效跟 watch
- 文档与 UI 说明：不要让两台机器同时写同一份 `.git`（Mutagen 的结论，这里同样适用）
- 可选只读「远端 Git 状态」诊断，避免用户把盘当共享 Git 服务器

验收：反复 `git status` 主要打本地缓存；远端变更仍能通过 watch 失效。

### Iter 63 — 性能门禁接到真实工作区

工作：

- 把 Iter 55 的 Git 基线、保存延迟、readdir、watch 延迟写入 `benchmarks/thresholds.json` 一类门禁
- soak 回填 Iter 45/48 留下的本地跑数

验收：CI 或脚本化 Windows 任务能挡住保存路径和 Git status 回归。

---

## 阶段 E — 弱网 local-first（Iter 64–65）

状态：已交付。

这是「高延迟下编辑还像本地」，不是网盘同步产品。

### Iter 64 — 热文件本地副本

工作：

- 打开或保存过的文件保留本地副本，可在短暂断线时继续读/写
- 工作区树仍以远端为准；未打开过的文件断线不可用（不做占位符云图标）
- 冲突：远端与本地都改过 → 活动页冲突，保留两边，不静默覆盖

验收：200ms+ RTT 下保存延迟接近本地；断线期间只保证已打开文件。

### Iter 65 — 限速与队列可视化

工作：

- 后台上传队列、带宽上限（给共享链路）
- 诊断里区分「协议 RTT」和「刷盘队列」

验收：保存 200 个小文件时 Explorer 不假死，活动页能看到队列耗尽。

---

## 阶段 F — 服务端交付（Iter 66–68）

状态：Iter 66–68 已交付。

### Iter 66 — 一条命令安装服务端

工作：

- Linux systemd 安装脚本：二进制、配置、token 生成、firewall 提示
- Windows 服务端同样给出 nssm/service 说明（工作区可以在 Windows 上）
- 首次输出：地址、token、健康检查 URL

验收：干净机器上十分钟内，客户端向导能连上并挂载。

### Iter 67 — 工作区 ACL 与只读协作者

工作：

- 现有只读挂载从客户端选项提升为服务端按令牌授权
- 审计已有 JSONL，补「谁挂了哪个根路径」的 status 视图

验收：只读令牌无法在盘上创建文件。

### Iter 68 — 企业向收口（可选）

工作：

- 短期证书或 SSO 换 token（仍不是云厂商 OAuth）
- 静默安装 MSI、策略限制盘符
- 不包含网盘、不包含多协议后端

若人力不足，本迭代可整段推迟，不影响 A–E 的产品完整性。

---

## 依赖与顺序

```text
51 保存合同 ──► 52 写回缓存 ──► 54 share/flush
                 │
                 ▼
            53 本地盘外观 ──► 55 Git 合同 ──► 56 push watch ──► 57 FSMonitor
                                                    │
                                                    ▼
                                         58 凭据 ──► 59 卷保活 ──► 60 CLI
                                                    │
                                                    ▼
                                         61 忽略目录 ──► 62 .git 策略 ──► 63 门禁
                                                    │
                                                    ▼
                                         64 local-first ──► 65 队列
                                                    │
                                                    ▼
                                         66 服务端安装 ──► 67 ACL ──► 68 可选企业
```

52 可以与 53 并行。55 依赖 51 和 53。56 依赖 53（本地卷通知更简单）。58 不依赖 Git，但不要插到 51 前面抢写路径。

## 每阶段完成时的用户可见结果

- **A 结束**：在 `V:` 上用 VS Code 保存、用资源管理器复制，行为接近本地盘。
- **B 结束**：在 `V:` 上 `git status` 可用，远端改文件编辑器会更新。
- **C 结束**：开机或开软件就能挂上，闪断不丢盘。
- **D 结束**：带 `node_modules` 的真实仓库可日常开发。
- **E 结束**：跨国 RTT 下保存不卡死。
- **F 结束**：同事按文档能自己架服务端，不必会编译本仓库。

## 和现有 Epic 的关系

`windows-client-productization-plan.md` 的 E1–E8（挂载、GUI、托盘、安装、诊断）已经基本落地。本计划接在 E9（文件系统语义与性能）上，并把 E10 收窄为「工作区交付」，删除任何网盘/多协议倾向。
