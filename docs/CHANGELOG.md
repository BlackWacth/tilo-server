# Tilo Server 变更记录

版本规则：SemVer（`主.次.修`，即 `v.xx.aa`）。**每次 commit 必须递增版本**并在本文件追加一行：
小修改/文档改 `patch`（aa）+1，新增功能或接口变更 `minor`（xx）+1，大型重构 `major`（v）+1。
递增用 `scripts/bump-version.sh [patch|minor|major]`，提交前可跑 `scripts/check-version.sh`。

## [0.1.1] — 2026-12-31

- 新增 `docs/ANDROID_TASKS.md`：来自 tilo-android 的变更/新增任务台账（`SC-xxx` → 状态 🆕 待接收 / 🚧 开发中 / ⏸ 待裁决 / ✅ 已完成 / ❌ 不采纳；字段：来源 / 登记日期 / 状态 / 裁决问题 / 服务端版本 / 说明 / 通知记录）
- `AGENT.md`：文档地图补 `ANDROID_TASKS.md`；硬性约定新增第 8 条「来自 android 的需求（跨 agent 协调）」——登记、待裁决通知用户一次并暂停、上线后通知 tilo-android agent
- 新增 `AGENTS.md`（软链 `AGENT.md`）：Hermes 等项目上下文文件只认 `AGENTS.md`，让 agent 进入仓库即自动加载项目规则

## [0.1.0] — 2026-12-30

- 首个版本基线：M1–M4 全部接口（auth / words·lookup·sentences / content version·manifest + 静态分发 / lessons / sync.progress）
- 内容包与课程规划（content.db + manifest + audio-pron.zip，lessons 1,508 课）
- 内容更新能力内置服务端：ETL 作为项目能力（`internal/etl`、`cmd/etl`、`tilo-server etl` 子命令），
  定时自动检查上游 word-atlas main 并更新（`internal/updater`，环境变量配置启用与时间）
- 应用版本号：`GET /healthz` 返回 `data.version`
