// Package version 服务端应用版本。
// 规则：SemVer（v.xx.aa = 主.次.修）；每次 commit 必须递增——小修改/文档 patch+1，
// 新增功能或接口变更 minor+1，大型重构 major+1。由 scripts/bump-version.sh 修改。
package version

// Version 当前版本，同时写入 /healthz 与启动日志。
const Version = "0.1.1"
