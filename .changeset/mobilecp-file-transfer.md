---
'@nomi-ai/contract': patch
'@nomi-ai/i18n': patch
---

feat(mobilecp): 已鉴权连接上的双向文件传输（单文件 25 MiB）。

新增手机协议 `files.info` / `files.put.*` / `files.list` / `files.get.chunk`，以及状态里只读的
`fileTransfer`（电脑「Nomi Mobile/From Phone」与「To Phone」路径）。文件只走已经配对并鉴权的
连接，不经网盘或 Nomi 服务器；超限明确报错，不截断。设置页展示落盘位置。
