---
'@nomi-ai/desktop-go': patch
---

fix(chat): 托管 Claude 运行时不再把前台长命令的任务事件判为后台工作

Claude Code 2.1.3x 会把运行较久的前台 Bash 命令提升为 `local_bash` 任务，并依次发 `system.task_started` / `task_progress` / `task_updated` / `task_notification`（`is_backgrounded=false`）；此前托管主对话整轮会被误判为 `background work/hooks unsupported` 而失败，典型场景是让模型跑测试或构建。现在这类前台 shell 任务事件按普通工具调用处理，命令结果照常送达；子代理、真正的后台任务、被移到后台的前台任务与 hook 仍然 fail closed。
