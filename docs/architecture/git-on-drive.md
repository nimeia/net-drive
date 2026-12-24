# Git 在 Developer Mount 盘符上

Git for Windows 跑在**这一台 Windows 客户端**上。远端只提供工作区文件，不运行 `git`。这是和 Remote SSH 的差异：正确性取决于盘符上的 mkdir、共享打开、刷新和监视合同。

## 合同

- `mkdir` 已存在的目录返回 `EEXIST`，不是 `EPERM`。`git init` 因此能在已有 `.git` 上继续。
- 空目录、大小写折叠、只读文件属性不能中断 `git add` / `commit` / `status` / `diff`。
- `.git/HEAD`、`index`、`refs` 走客户端热路径：getattr 命中路径缓存，小文件命中本地字节缓存；watch 事件使缓存失效。
- 不要让两台机器同时写同一份 `.git`。本机 Git 把盘符当工作区，不是共享 Git 服务器。
- Hello、`/status` 和桌面诊断提供只读远端 Git 提示（branch / HEAD）。这是诊断，不是让两台机器共用远端 `.git`。

## 基线

`TestGitStatusWalkRecordsBaseline` 记录约 1000 个文件的 getattr 走时。门禁见 `benchmarks/thresholds.json` 中的 `BenchmarkGitStatusWalk1000`。
