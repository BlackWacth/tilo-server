# M1 设计文档 — 工程骨架 + 注册/登录

版本：v1  日期：2026-12-29  状态：已实现

对应 PRD 里程碑 M1。对接层面见 `docs/API.md`，错误码见 `docs/ERROR_CODES.md`。

## 1. 总体架构

```mermaid
flowchart LR
    C[tilo-android] -- HTTPS/JSON --> H[net/http ServeMux
    路由注册在 main.go]
    H --> MW[api.WithRecovery + api.WithLogging]
    MW --> AH[auth.Handler
    参数绑定/响应信封]
    AH --> AS[auth.Service
    校验/bcrypt/JWT/轮转]
    AS --> UR[store.UserRepo]
    AS --> TR[store.TokenRepo]
    UR & TR --> DB[(SQLite
    WAL)]

    subgraph errs[internal/errs]
        E[AppError 统一错误
        code + HTTP + details]
    end
    AH -.错误映射.-> E
    AS -.错误映射.-> E
```

依赖方向：`main → auth → store`，`main → api`，`api` 与 `auth` 互不依赖（`auth/handler.go` 使用 `api` 的信封输出工具，`api` 不反向依赖 `auth`）。路由注册集中在 `cmd/server/main.go`，新模块在此追加一行 `mux.HandleFunc`。

## 2. 分层职责

| 层 | 包 | 职责 | 不做 |
|---|---|---|---|
| 传输 | `internal/api` | 统一响应信封 `WriteOK/WriteError`、JSON 解码（1MB 上限）、日志/panic 中间件 | 不含业务逻辑 |
| 接口 | `internal/auth` Handler | 参数绑定、调 Service、输出信封 | 不做校验/加密 |
| 业务 | `internal/auth` Service | 字段校验、bcrypt、JWT 签发、refresh 轮转 | 不直接碰 SQL |
| 存储 | `internal/store` | SQLite 迁移 + 仓库实现；`ErrNotFound/ErrDuplicate` 语义错误 | 不懂 HTTP |
| 错误 | `internal/errs` | 预定义 `AppError`（code/HTTP/message/details） | — |

## 3. 注册/登录流程

### 3.1 注册

```mermaid
sequenceDiagram
    participant App as 客户端
    participant H as auth.Handler
    participant S as auth.Service
    participant DB as store

    App->>H: POST /auth/register {username, password}
    H->>S: Register(ctx, username, password)
    S->>S: 正则校验 username / 8-16位 password
    alt 校验失败
        S-->>H: ErrValidation(10003, details=字段明细)
        H-->>App: 400 {ok:false, error:{code:10003, details:[...]}}
    end
    S->>S: bcrypt(password, cost=12)
    S->>DB: CreateUser(username, hash)
    alt 用户名重复（UNIQUE COLLATE NOCASE）
        DB-->>S: ErrDuplicate
        S-->>App: 409 {code:10001}
    end
    S->>S: 签发 access JWT + 生成 refresh(32B随机)
    S->>DB: 存 refresh 的 SHA-256（明文不落库）
    S-->>App: 201 {user, tokens}
```

### 3.2 登录

```mermaid
sequenceDiagram
    participant App as 客户端
    participant S as auth.Service
    participant DB as store

    App->>S: POST /auth/login {username, password}
    S->>DB: GetByUsername
    alt 用户不存在
        S-->>App: 401 {code:10002}
    end
    S->>S: bcrypt.CompareHashAndPassword
    alt 密码错误
        S-->>App: 401 {code:10002}
    end
    S->>S: 签发新 token 对
    S-->>App: 200 {user, tokens}
```

**防枚举**：用户不存在与密码错误返回完全相同的 `10002`。

### 3.3 刷新（rotation）

```mermaid
sequenceDiagram
    participant App as 客户端
    participant S as auth.Service
    participant DB as store

    App->>S: POST /auth/refresh {refresh_token}
    S->>DB: 按 SHA-256 查 token
    alt 不存在 / 已作废 / 已过期
        S-->>App: 401 {code: 10004 / 10006 / 10005}
    end
    S->>DB: 作废旧 token（revoked=1）
    S->>S: 签发全新 token 对
    S-->>App: 200 {tokens}
    Note over App: 必须丢弃旧 refresh，保存新对；<br/>旧 token 重放将得 10006
```

登出 = 直接作废指定 refresh token（幂等）。

## 4. 关键决策

| 决策 | 选择 | 理由 |
|---|---|---|
| 密码哈希 | bcrypt cost 12 | 行业默认；8-16 位明文限制下成本可接受 |
| access token | JWT HS256，claims 仅 `sub/iat/exp`，15 分钟 | 无状态校验；MVP 单角色不做权限模型 |
| refresh token | 32 字节随机 hex，仅存 SHA-256 | 明文不落库，库泄露不至被重放 |
| 轮转策略 | 一次一用 + 服务端 revoked 标记 | 检测重放；登出/踢设备都能落库执行 |
| 用户名唯一 | SQLite `UNIQUE COLLATE NOCASE` | Hunter 与 hunter 视为同一账号 |
| 时间存储 | RFC3339 UTC 字符串 | SQLite 无原生时区类型，统一 UTC 避免歧义 |
| 驱动 | modernc.org/sqlite（纯 Go 无 CGO） | Docker 多阶段构建零依赖，交叉编译友好 |
| 并发 | 单连接（MaxOpenConns=1）+ busy_timeout 5s | 起步写并发低，最稳；上量迁 PostgreSQL 时删除 |

## 5. 数据模型

```mermaid
erDiagram
    users ||--o{ refresh_tokens : "1:N"

    users {
        int id PK
        string username UK "NOCASE 唯一"
        string password_hash "bcrypt cost 12"
        datetime created_at
        datetime updated_at
    }
    refresh_tokens {
        int id PK
        int user_id FK
        string token_hash UK "SHA-256 hex"
        datetime expires_at "签发+30天"
        bool revoked "轮转/登出置1"
        datetime created_at
    }
```

迁移以 `CREATE TABLE IF NOT EXISTS` 内嵌于 `store.Open`，启动即建表（M1 阶段够用；引入破坏性变更时再上版本化迁移工具）。

## 6. 工程约定

- Go 1.24，标准库 `net/http`（1.22+ 方法+路径模式路由，如 `POST /api/v1/auth/login`），无第三方路由框架
- 环境变量：`TILO_ADDR`（默认 `:8080`）、`TILO_DB_PATH`（默认 `data/tilo.db`）、`TILO_JWT_SECRET`（生产必须设置，缺省用 dev 值并打警告）
- 优雅退出：SIGINT/SIGTERM → `srv.Shutdown(10s)`
- 新模块 checklist：`internal/<mod>` 建包 → `errs` 登记错误码 → `docs/ERROR_CODES.md` 登记 → `docs/API.md` 追加接口章节 → `main.go` 加路由

## 7. 构建与验证

```bash
# 本机无 Go，统一用 Docker 构建
docker build -t tilo-server .
docker run --rm -p 8080:8080 -e TILO_JWT_SECRET=<secret> -v $PWD/data:/app/data tilo-server

# 开发期快速验证
docker run --rm -v $PWD:/src -w /src golang:1.24-alpine sh -c "go vet ./... && go test ./..."
```
