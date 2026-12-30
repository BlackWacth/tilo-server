# AGENT.md — Tilo Server 项目指南（供 AI Agent 快速上手）

改动任何代码前先读完本文档；需要产品背景再看 docs/PRD.md。

## 项目一句话

Tilo 服务端：「以句子为中心」的英语学习 App 后端——内容分发 + 账号体系 + 学情同步。重计算（ASR 转写、发音打分、FSRS 调度）全部在端侧完成，本服务只做内容仓库、JWT 账号、进度快照。

## 技术栈

- Go 1.24，标准库 `net/http`（1.22+ 方法+路径模式路由，如 `POST /api/v1/auth/login`），**无第三方路由框架**
- SQLite（modernc.org/sqlite 纯 Go 驱动，无 CGO），启动时自动建表
- 第三方依赖仅 3 个且已在 go.mod 锁版本：jwt/v5、x/crypto(bcrypt)、sqlite

## 文档地图

| 文档 | 内容 |
|---|---|
| `docs/PRD.md` | 产品定位、架构、里程碑状态表（**每次任务后必须更新状态**） |
| `docs/API.md` | 客户端对接的唯一依据（统一信封 + 各模块接口）；新接口实现验收后同步落在这里 |
| `docs/ERROR_CODES.md` | 错误码分段标准（10xxx auth / 20xxx 内容 / 30xxx 同步 / 40000+ 通用 / 50000 内部） |
| `docs/DESIGN_M1.md` | M1 设计：分层职责、注册/登录/token 轮转（含图） |
| `docs/DESIGN_M2.md` | M2 设计：ETL 管道、lemma 策略、lookup/sentences API（含图） |
| `docs/DESIGN_M3.md` | M3 设计+验收：音频资产、内容包版本/manifest、课程规划、静态分发（含图） |
| `docs/DESIGN_M4.md` | M4 设计+验收：进度同步 + 多设备（rev 游标、按条 LWW、tombstone、稳定键） |

## 目录与依赖方向

```
cmd/server/       入口：配置、路由注册（新模块在此加一行 mux.HandleFunc）、优雅退出
internal/api/     统一响应信封 WriteOK/WriteError、JSON 解码(1MB上限)、日志/panic/JWT 中间件；不含业务
internal/auth/    注册/登录/JWT 签发/refresh 轮转（Handler + Service）
internal/word/    /words/{id}、/lookup（M2）
internal/sentence/ /sentences 句子流（M2）
internal/lesson/  /lessons 列表、/lessons/{code}/sentences（M3，课程由 ETL 生成）
internal/content/ manifest 加载 + content/version、content/manifest + 静态分发 /audio /content（M3，公开无 JWT）
internal/sync/    /sync/progress 推送/拉取（M4：rev 游标 + 按条 LWW + tombstone；包名 sync，main.go 里别名 progresssync）
internal/errs/    统一业务错误（code + HTTP 状态 + 字段级 details）
internal/store/   SQLite 迁移与仓库层（ErrNotFound/ErrDuplicate 语义错误）
internal/etl/     构建期：word-atlas 导入 + 课程生成 + 内容包打包（M2/M3）
```

依赖方向：`cmd → auth → store`，`cmd → api`；**api 与 auth 互不依赖**（路由组装在 main.go）。

## 硬性约定

1. 所有响应走统一信封 `{"ok":true,"data"}` / `{"ok":false,"error":{code,message,details}}`；客户端业务分支必须用 `code`，不能依赖 HTTP 状态码
2. 新增模块 checklist：`internal/<mod>` 建包 → `errs` 登记错误码 → `docs/ERROR_CODES.md` 登记 → `docs/API.md` 追加章节 → `main.go` 加路由
3. 密码 8–16 位（产品要求）；bcrypt cost 12；refresh token 只存 SHA-256、一次一用轮转；登录失败统一 10002 防枚举
4. 时间一律 RFC3339 UTC 字符串；SQLite 单连接（MaxOpenConns=1），迁 PostgreSQL 时再放开
5. 对外文档（API.md/ERROR_CODES.md）与代码同步改，不允许代码先行文档滞后合并

## 构建/验证（本机无 Go，一律走 Docker）

```bash
# 编译检查。GOPROXY 必须显式设 goproxy.cn（默认代理在本机网络近乎零速）；go 卷是依赖缓存
docker run --rm -e GOPROXY=https://goproxy.cn,direct \
  -v "$PWD":/src -v ~/.hermes/cache/scratch/tilo-go-cache:/go \
  -w /src golang:1.24-alpine sh -c 'go vet ./... && go build ./... && echo BUILD_OK'

# 构建期数据 + ETL（带音频需先 scripts/fetch-audio.sh，生成 data/audio/{uk,us}）
# 关键：--user "$(id -u):$(id -g)" + HOME=/tmp，否则容器以 root 产出 data/content/* 归 root
docker run --rm --user "$(id -u):$(id -g)" -e HOME=/tmp -e GOPROXY=https://goproxy.cn,direct \
  -v "$PWD":/src -v ~/.hermes/cache/scratch/tilo-go-cache:/go -w /src \
  golang:1.24-alpine go run ./internal/etl -source data/word-atlas.json -db data/tilo.db -with-audio

# 镜像构建 + 容器实测接口（data 卷必须挂进 /app/data：tilo.db + content/ + audio/）
docker build -t tilo-server .
docker run -d --name tilo-test -p 18080:8080 -e TILO_JWT_SECRET=test-secret \
  -v "$PWD/data":/app/data tilo-server
```

## 易错点（M4 踩过）

1. `progress.rev` 每用户独立单调（事务内 `SELECT COALESCE(MAX(rev),0)+1 WHERE user_id=?`），不是全局序列；断言 rev 精确值要用新注册用户
2. 拉取 `limit` 上限 500（默认 200），`since/limit` 非法统一 `30002`；`limit` 不是 `30001` 的条目错误
3. 推送**不返回游标**：游标只由 pull 推进；自己的推送会在后续 pull 回声，客户端幂等跳过；`applied` 但内容/时间戳都没变时 rev 不变（幂等 no-op）
4. `deleted` 用 `json.RawMessage` 手动解析，非布尔走 `30001`（否则整个请求解码失败变成 `40000`）；`item_type` 等字段类型错仍然走 `40000`
5. `updated_at` 接受任意 RFC3339 偏移，服务端规范化为 UTC 秒级存储后再 LWW 比较；超前 server_time >5min 拒绝（30001）
6. 给 API.md 加新章节时附录要顺延（M4 同步模块是 §5，附录变 §6）

## 易错点（M3 踩过）

1. 运行镜像 manifest 启动时载入内存：重跑 ETL 生成新内容包后**必须重启容器**才生效；manifest 缺失时 content 端点返回 `20004`（503）不是崩溃
2. 静态路由 `/audio/{kind}/{file}`、`/content/db`、`/content/audio-pron.zip` **不挂 JWT**（immutable 缓存与鉴权头互斥），注册在 main.go 时不要包 authed()；`http.HandlerFunc(...)` 包装成 http.Handler 再 `mux.Handle`
3. 音频 kind 白名单只有 `uk`/`us`（`ex` 已弃用→`20005`）；word_id 白名单 `^[a-z0-9-]+$` 防穿越
4. ETL 产出的 `data/content/*` 默认归 root（容器内），用 `--user $(id -u):$(id -g)` 规避，否则要 sudo chown

## 易错点（M1/M2 踩过）

1. ETL 单遍边插边查会覆盖率虚低（预建词典一次性收集）；lemma 索引边扫边插触发外键立即检查失败（内存收集统一刷库）
2. 运行镜像缺 WORKDIR 会落在挂载卷外的空库（Dockerfile WORKDIR /app + TILO_DB_PATH 相对路径）
3. modernc sqlite 不能 Scan 进 json.RawMessage（Scan string）；lookup 输入必须先 normalizeInput 剥标点

## 任务收尾（每次）

1. 验收：编译 + 接口实测（curl 全流程，不只测 happy path）
2. 更新 `docs/PRD.md` §9 里程碑状态表（⬜ 未开始 / 🔨 进行中 / ✅ 完成，✅ 附日期与 commit）
3. 同步 API.md / ERROR_CODES.md
4. `git push` 后核对本地与 `git ls-remote` commit 一致
