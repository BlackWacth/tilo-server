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
| `docs/CONTENT_UPDATE.md` | 内容自动更新 + 内置 ETL：配置、流水线、备份/回滚、上游删词删句处理、更新记录 |
| `docs/CHANGELOG.md` | 应用版本变更记录（每次 commit 必须追加） |
| `docs/ANDROID_TASKS.md` | 来自 tilo-android 的变更/新增任务台账（`SC-xxx` → 状态流转 / 裁决 / 服务端版本） |

## 目录与依赖方向

```
cmd/server/       入口：配置、路由注册（新模块在此加一行 mux.HandleFunc）、优雅退出；
                  子命令 etl（内置 ETL）/ update-content（手动更新）/ version
cmd/etl/          构建期 ETL CLI（与 internal/etl 同源；服务器上可用 tilo-server etl 替代）
internal/api/     统一响应信封 WriteOK/WriteError、JSON 解码(1MB上限)、日志/panic/JWT 中间件；不含业务
internal/auth/    注册/登录/JWT 签发/refresh 轮转（Handler + Service）
internal/word/    /words/{id}、/lookup（M2）
internal/sentence/ /sentences 句子流（M2）
internal/lesson/  /lessons 列表、/lessons/{code}/sentences（M3，课程由 ETL 生成）
internal/content/ manifest 加载 + content/version、content/manifest + 静态分发 /audio /content（M3，公开无 JWT）
internal/sync/    /sync/progress 推送/拉取（M4：rev 游标 + 按条 LWW + tombstone；包名 sync，main.go 里别名 progresssync）
internal/errs/    统一业务错误（code + HTTP 状态 + 字段级 details）
internal/store/   SQLite 迁移与仓库层（ErrNotFound/ErrDuplicate 语义错误）
internal/etl/     内容 ETL 库：word-atlas 导入 + 课程生成 + 内容包打包（CLI 与服务端共用）
internal/updater/ 内容自动更新流水线：检查上游 main → 下载校验 → staging ETL → 备份/切换/报告（内置定时器）
internal/version/ 应用版本号（SemVer，scripts/bump-version.sh 修改）
```

依赖方向：`cmd → auth → store`，`cmd → api`；**api 与 auth 互不依赖**（路由组装在 main.go）。

## 硬性约定

1. 所有响应走统一信封 `{"ok":true,"data"}` / `{"ok":false,"error":{code,message,details}}`；客户端业务分支必须用 `code`，不能依赖 HTTP 状态码
2. 新增模块 checklist：`internal/<mod>` 建包 → `errs` 登记错误码 → `docs/ERROR_CODES.md` 登记 → `docs/API.md` 追加章节 → `main.go` 加路由
3. 密码 8–16 位（产品要求）；bcrypt cost 12；refresh token 只存 SHA-256、一次一用轮转；登录失败统一 10002 防枚举
4. 时间一律 RFC3339 UTC 字符串；SQLite 单连接（MaxOpenConns=1），迁 PostgreSQL 时再放开
5. 对外文档（API.md/ERROR_CODES.md）与代码同步改，不允许代码先行文档滞后合并
6. **版本管理**：每次 commit 必须递增 `internal/version/version.go` 的版本（`scripts/bump-version.sh [patch|minor|major]`：小修/文档 patch+1，新功能/接口变更 minor+1，大型重构 major+1）并在 `docs/CHANGELOG.md` 追加一行；提交前可跑 `scripts/check-version.sh`
7. 内容数据（content.db/音频）由内置 ETL + 自动更新维护，不要手改 `data/content/*`；更新流程见 docs/CONTENT_UPDATE.md
8. **来自 android 的需求（跨 agent 协调）**：`tilo-android/docs/SERVER_CHANGES.md` 的 `SC-xxx` 是需求来源（只读）；每条需求登记到本仓 `docs/ANDROID_TASKS.md`（唯一任务台账，server 独占写），按状态流转 🆕 待接收 → 🚧 开发中 / ⏸ 待裁决 → ✅ 已完成 / ❌ 不采纳。**需要用户裁决**的：写清裁决问题 + 选项，状态改 ⏸，用 `hermes send --to feishu:oc_d727974530f0468c0a810d7a7b8cf2b6`（+ 本会话回复里说明）**通知用户一次**后暂停，不重复催办；**不需要裁决**的直接开发。完成后更新台账状态（写服务端版本/commit/日期），再用 `message_agent(target="tilo-android")` 通知 android 联调（同一 SC 不重复通知）。android 收到通知后才改它自己的 SC 状态。

## 构建/验证（本机无 Go，一律走 Docker）

```bash
# 编译检查。GOPROXY 必须显式设 goproxy.cn（默认代理在本机网络近乎零速）；go 卷是依赖缓存
docker run --rm -e GOPROXY=https://goproxy.cn,direct \
  -v "$PWD":/src -v ~/.hermes/cache/scratch/tilo-go-cache:/go \
  -w /src golang:1.24-alpine sh -c 'gofmt -l . && go vet ./... && go build ./... && go test ./... && echo BUILD_OK'

# 构建期数据 + ETL（带音频需先 scripts/fetch-audio.sh，生成 data/audio/{uk,us}）
# 关键：--user "$(id -u):$(id -g)" + HOME=/tmp，否则容器以 root 产出 data/content/* 归 root
docker run --rm --user "$(id -u):$(id -g)" -e HOME=/tmp -e GOPROXY=https://goproxy.cn,direct \
  -v "$PWD":/src -v ~/.hermes/cache/scratch/tilo-go-cache:/go -w /src \
  golang:1.24-alpine go run ./cmd/etl -source data/word-atlas.json -db data/tilo.db -with-audio
# 也可用部署后的二进制：tilo-server etl -source ... -db ... -with-audio

# 镜像构建 + 容器实测接口（data 卷必须挂进 /app/data：tilo.db + content/ + audio/）
docker build -t tilo-server .
docker run -d --name tilo-test -p 18080:8080 -e TILO_JWT_SECRET=test-secret \
  -v "$PWD/data":/app/data tilo-server
```

## 易错点（内容更新/0.1.0 新增）

1. 打包 `content.db` 时必须剥离 `users/refresh_tokens/progress` 三张用户表——`progress` 也是用户数据，漏剥会把进度泄漏进内容包并导致 version 随用户数据乱变
2. `content.db` 的内容表替换在 `internal/updater` 里用 `ATTACH staging AS stg` + 单事务 `DELETE/INSERT SELECT`，靠 `store.Open` 的 `MaxOpenConns=1` 保证顺序；更新期间请求会短暂排队（秒级）
3. 应用更新后内存 manifest 要 `content.Handler.Reload()`（mutex 保护）；手动 `tilo-server update-content` 是独立进程，**运行中的服务需重启**才能刷新
4. 音频目录整目录替换（`data/audio.prev` → 成功即删）解决上游删除的孤儿 mp3；不要再用「只增不删」的 fetch 覆盖方式做更新
5. 更新下载/校验失败必须零副作用（先 staging 全量校验再碰线上）；测试用 httptest 模拟 GitHub API + tarball + PUBLIC_MANIFEST（见 internal/updater/updater_test.go）
6. 运行镜像（alpine）内置 HTTPS 调用需要 `apk add ca-certificates`（Dockerfile 已加），`TZ` 需要 tzdata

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
