# Tilo Server

Tilo 服务端：内容分发 + 账号体系 + 学情同步。Go + chi + SQLite。

产品与架构见 [docs/PRD.md](docs/PRD.md)。

## 快速开始

```bash
go run ./cmd/server          # 启动，默认 :8080
go run ./internal/etl        # 构建期：导入 word-atlas 数据（M2）
```

## 模块

| 目录 | 职责 |
|---|---|
| `cmd/server` | 入口 |
| `internal/api` | 路由 + handler + 中间件 |
| `internal/auth` | 注册/登录/JWT |
| `internal/etl` | word-atlas 导入（构建期） |
| `internal/store` | 数据访问 |
| `internal/media` | 音频静态分发 |
