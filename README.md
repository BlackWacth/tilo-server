# Tilo Server

Tilo 服务端：内容分发 + 账号体系 + 学情同步。Go 1.24（标准库 net/http）+ SQLite。

- 产品与架构：[docs/PRD.md](docs/PRD.md)
- **客户端对接：[docs/API.md](docs/API.md)**（统一信封格式 + 各模块接口，每模块启动时在此追加）
- 错误码标准：[docs/ERROR_CODES.md](docs/ERROR_CODES.md)（码段按模块划分，每模块启动时登记）
- M1 设计文档：[docs/DESIGN_M1.md](docs/DESIGN_M1.md)
- M2 设计文档：[docs/DESIGN_M2.md](docs/DESIGN_M2.md)（ETL/词条/句子）
- M3 设计文档：[docs/DESIGN_M3.md](docs/DESIGN_M3.md)（内容包版本/音频分发/课程规划）
- M4 设计文档：[docs/DESIGN_M4.md](docs/DESIGN_M4.md)（进度同步 + 多设备）
- 内容自动更新 + 内置 ETL：[docs/CONTENT_UPDATE.md](docs/CONTENT_UPDATE.md)
- 版本变更记录：[docs/CHANGELOG.md](docs/CHANGELOG.md)（当前 `0.1.0`）

## 里程碑

- [x] M1：工程骨架 + 统一信封/错误码 + 注册/登录/JWT/refresh 轮转
- [x] M2：ETL 导入 word-atlas（覆盖率 93.9%）+ words/lookup/sentences API + JWT 鉴权中间件
- [x] M3：内容包版本化 + 单词发音分发（uk/us 14,596 文件）+ 课程规划（1,508 课）+ 按课加载 API
- [x] M4：进度同步 + 多设备（rev 游标 + 按条 LWW + tombstone；word/sentence 终态快照；POST/GET /api/v1/sync/progress）

## 快速开始

本机无需安装 Go，统一用 Docker：

```bash
# 1) 准备构建期数据（首次）
scripts/fetch-atlas.sh          # word-atlas.json ~8MB
scripts/fetch-audio.sh          # 单词发音 uk/us（~120MB，输出 data/audio/{uk,us}）
docker run --rm --user "$(id -u):$(id -g)" -e HOME=/tmp \
  -e GOPROXY=https://goproxy.cn,direct \
  -v "$PWD":/src -v ~/.hermes/cache/scratch/tilo-go-cache:/go -w /src \
  golang:1.24-alpine go run ./cmd/etl -source data/word-atlas.json -db data/tilo.db -with-audio
# 产出：data/tilo.db（运行库）、data/content/{content.db,manifest.json,audio-pron.zip}

# 2) 构建镜像并运行
docker build -t tilo-server .
docker run -d --name tilo-server -p 8080:8080 \
  -e TILO_JWT_SECRET=<生产密钥> \
  -v $PWD/data:/app/data tilo-server
# 或：docker compose up -d（读 .env 的 TILO_JWT_SECRET，宿主端口 18080）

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
| `TILO_CONTENT_AUTO_UPDATE` | 关 | 内置内容自动更新：`1` 启用（见 docs/CONTENT_UPDATE.md） |
| `TILO_CONTENT_UPDATE_AT` | `04:30` | 每天检查上游的本地时刻 `HH:MM`（需设 `TZ`） |
| `TILO_CONTENT_UPDATE_EVERY_DAYS` | `1` | 最小检查间隔天数（2 = 每两天） |
| `TILO_CONTENT_REPO` | `designfuchen/word-atlas` | 上游仓库（镜像/fork 时改） |

子命令：`tilo-server etl ...`（内置 ETL）、`tilo-server update-content [--check|--force]`（手动检查/更新）、`tilo-server version`。

## 模块

| 目录 | 职责 |
|---|---|
| `cmd/server` | 入口：配置、依赖装配、路由注册（新模块在此加一行 `mux.HandleFunc`）、优雅退出 |
| `internal/api` | 统一响应信封、JSON 解码（1MB 上限）、日志/panic 中间件；不含业务 |
| `internal/auth` | 注册/登录/JWT 签发/refresh 轮转 |
| `internal/errs` | 统一业务错误（code + HTTP 状态码 + 字段级 details） |
| `internal/store` | SQLite 迁移与仓库层 |
| `internal/etl` | 构建期：word-atlas 导入 + 课程生成 + 内容包打包（`-with-audio`） |
| `internal/word` | /words/{id}、/lookup |
| `internal/sentence` | /sentences 句子流 |
| `internal/lesson` | /lessons 课程列表、/lessons/{code}/sentences |
| `internal/content` | manifest 加载 + content/version、content/manifest + /audio /content 静态分发（公开无 JWT，immutable） |
| `internal/sync` | /sync/progress 推送（按条 LWW 裁决 + rev 分配）与增量拉取（M4） |
| `internal/updater` | 内容自动更新流水线（检查上游 main/下载校验/备份切换/报告/定时器） |
| `internal/version` | 应用版本号（SemVer；`scripts/bump-version.sh`） |
| `cmd/etl` | 构建期 ETL CLI（与 `internal/etl` 同源） |

依赖方向：`cmd → auth → store`，`cmd → api`；`api` 与 `auth` 互不依赖。新增模块 checklist 见 DESIGN_M1.md §6。

## 部署（yecao）

现网部署在 yecao（`68.64.176.196`）`/root/tilo-server`：**systemd 跑裸二进制**（`bin/tilo-server` + `.env` + `data/`，监听 `:18080`），联调更新 = 编译二进制 → scp → `systemctl restart tilo-server`（~10s）；公网入口 **`https://tilo.sowhat.vip`**（Pangolin/Traefik 443 + Let's Encrypt 自动证书），`http://68.64.176.196:18080` 作直连调试；仓库仍保留 `docker-compose.yml` 作镜像部署备选。完整流程、启停、验证与排错见 `works/deploy/tilo-server/DEPLOY_LOG.md`。
