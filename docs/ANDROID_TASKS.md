# ANDROID_TASKS.md — 来自 tilo-android 的变更 / 新增任务台账

本文件是 tilo-server 侧处理 android 需求（`tilo-android/docs/SERVER_CHANGES.md` 里的 `SC-xxx`）的**唯一任务台账**。
**独占写入**：只有 tilo-server agent 写本文件；android 只写自己仓库的 `docs/SERVER_CHANGES.md`。
任务状态以本文件为准，通知（`message_agent`）只传指针不改状态。流程见 `AGENT.md` 硬性约定 8 与 skill `tilo-server-dev`「跨 agent 协调」。

## 状态标记

| 标记 | 含义 | 下一步 |
| :--- | :--- | :--- |
| 🆕 待接收 | 已收到 android 通知，尚未 triage | server 读 SC 原文 → 判定是否需要用户裁决 |
| 🚧 开发中 | 不需要用户裁决，直接开发 | 开发完成 + 验收 + 推送后改 ✅ 并通知 android |
| ⏸ 待裁决 | 需要用户裁决；**已通知用户一次，任务暂停** | 等用户答复；答复后转 🚧 或 ❌，不重复催办 |
| ✅ 已完成 | 已实现并上线（写服务端版本 / commit / 日期） | 已通知 android 联调；android 侧状态回填在 `SERVER_CHANGES.md` |
| ❌ 不采纳 | 不做（写原因） | 已通知 android |

## 每条任务固定字段

- **来源**：`SC-xxx`（`tilo-android/docs/SERVER_CHANGES.md`，只读）
- **登记日期**：YYYY-MM-DD
- **状态**：🆕 待接收 / 🚧 开发中 / ⏸ 待裁决 / ✅ 已完成 / ❌ 不采纳
- **裁决问题**（仅 ⏸）：一句话写清要用户定什么 + 可选项（选项 A / 选项 B）
- **服务端版本**（✅）：`internal/version` 版本号 + commit（短 hash）+ 上线日期
- **说明**：实现要点 / 改动文件 / 对客户端的影响 / 回滚点
- **通知记录**：通知 android 的时间与方式；通知用户的时间（⏸ 时只通知一次）

---

## SC-001 公开版内容版本接口（免 JWT） — 🆕 待接收

- **来源**：`SC-001`（`tilo-android/docs/SERVER_CHANGES.md`，登记于 2026-12-30，android 版本 0.1.0）
- **登记日期**：2026-12-31
- **状态**：🆕 待接收（尚未 triage：需要判定是否涉及鉴权边界变更 → 若属于需要用户裁决的范围，改 ⏸ 并通知用户一次）
- **裁决问题**：待 triage 填写
- **服务端版本**：—
- **说明**：android 希望有免 JWT 的内容版本查询入口（二选一：新增公开 `GET /content/version`，或把 `GET /api/v1/content/version` 设为免鉴权）。涉及内容接口的鉴权边界，triage 时先判断是否需要用户裁决。
- **通知记录**：android 侧已登记（SC-001 🔵 待服务端确认）；尚无 agent 间通知记录
