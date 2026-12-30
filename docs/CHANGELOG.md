# Tilo Server 变更记录

版本规则：SemVer（`主.次.修`，即 `v.xx.aa`）。**每次 commit 必须递增版本**并在本文件追加一行：
小修改/文档改 `patch`（aa）+1，新增功能或接口变更 `minor`（xx）+1，大型重构 `major`（v）+1。
递增用 `scripts/bump-version.sh [patch|minor|major]`，提交前可跑 `scripts/check-version.sh`。

## [0.1.0] — 2026-12-30

- 首个版本基线：M1–M4 全部接口（auth / words·lookup·sentences / content version·manifest + 静态分发 / lessons / sync.progress）
- 内容包与课程规划（content.db + manifest + audio-pron.zip，lessons 1,508 课）
- 内容更新能力内置服务端：ETL 作为项目能力（`internal/etl`、`cmd/etl`、`tilo-server etl` 子命令），
  定时自动检查上游 word-atlas main 并更新（`internal/updater`，环境变量配置启用与时间）
- 应用版本号：`GET /healthz` 返回 `data.version`
