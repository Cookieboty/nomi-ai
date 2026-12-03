---
'@nomi-ai/ai-chat': patch
---

fix(chat): 完善模型目录刷新失败缓存回退与托管默认底座偏好清理

Keeps valid cached model catalogs with a refreshError notice when non-auth refreshes fail, and tightens managed default runtime preference sanitization.
