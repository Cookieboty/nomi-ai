---
'@nomi-ai/contract': patch
'@nomi-ai/i18n': patch
---

fix(tasks): 修复托管会话（CLI 底座）无法发送 Nomi 后台任务的问题，改由内核单写者在空闲会话中写入任务记录（`tasks.handoffFromChat` 新增可选幂等键 `messageId`）
