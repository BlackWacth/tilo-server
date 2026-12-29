# Tilo Server

Tilo 服务端：内容分发 + 账号体系 + 学情同步。Go 1.24（标准库 net/http）+ SQLite。

- 产品与架构：[docs/PRD.md](docs/PRD.md)
- **客户端对接：[docs/API.md](docs/API.md)**（统一信封格式 + 各模块接口，每模块启动时在此追加）
- 错误码标准：[docs/ERROR_CODES.md](docs/ERROR_CODES.md)（码段按模块划分，每模块启动时登记）
- M1 设计文档：[docs/DESIGN_M1.md](docs/DESIGN_M1.md)

## 里程碑

- [x] M1：工程骨架 + 统一信封/错误码 + 注册/登录/JWT/refresh 轮转
- [x] M2：ETL 导入 word-atlas（覆盖率 93.9%）+ words/lookup/sentences API + JWT 鉴权中间件
- [ ] M3：内容包版本化 + 音频分发
- [ ] M4：进度同步 + 多设备

## 快速开始

本机无需安装 Go，统一用 Docker：

```bash
# 构建镜像并运行
docker build -t tilo-server .
docker run -d --name tilo-server -p 8080:8080 \
  -e TILO_JWT_SECRET=<生产密钥> \
  -v $PWD/data:/app/data tilo-server

# 开发期快速编译检查（依赖缓存挂在 scratch 卷）
docker run --rm -e GOPROXY=https://goproxy.cn,direct \
  -v $PWD:/src -v ~/.hermes/cache/scratch/tilo-go-cache:/go \
  -w /src golang:1.24-alpine sh -c 'go vet ./... && go build ./...'
```

## 配置

| 环境变量 | 默认值 | 说明 |
|---|---|---|
| `TILO_ADDR` | `:8080` | 监听地址 |
| `TILO_DB_PATH` | `data/tilo.db` | SQLite 路径（自动建目录/建表） |
| `TILO_JWT_SECRET` | dev 值（打警告） | JWT 签名密钥，生产必设 |

## 模块

| 目录 | 职责 |
|---|---|
| `cmd/server` | 入口：配置、依赖装配、路由注册（新模块在此加一行 `mux.HandleFunc`）、优雅退出 |
| `internal/api` | 统一响应信封、JSON 解码（1MB 上限）、日志/panic 中间件；不含业务 |
| `internal/auth` | 注册/登录/JWT 签发/refresh 轮转 |
| `internal/errs` | 统一业务错误（code + HTTP 状态码 + 字段级 details） |
| `internal/store` | SQLite 迁移与仓库层 |
| `internal/etl` | word-atlas 导入（构建期，M2） |
| `internal/media` | 音频静态分发（M3） |

依赖方向：`cmd → auth → store`，`cmd → api`；`api` 与 `auth` 互不依赖。新增模块 checklist 见 DESIGN_M1.md §6。
