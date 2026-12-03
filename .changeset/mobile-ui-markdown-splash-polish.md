---
---

feat(mobile): 重构手机端三栏架构与视觉排版，升级纯矢量启动动效与 Markdown 渲染，修复并发缓存与传输边界问题

Refines the Flutter mobile app into a 3-tab layout (Sessions, Workbench, Settings) with unified 1.75px Tabler outline icons and restrained typography, replaces the bitmap splash with a pure-vector brand lockup animation, upgrades Markdown rendering (collapsible/wrappable code blocks, diff highlighting, GFM alerts, math formulas, and collapsible thinking/tool traces), and hardens client cache writes, UTF-8/emoji truncation, and relay lifecycle cleanup.
