# M4 设计文档 — 进度同步 + 多设备

版本：v0.2（定稿 + 实现验收）  
日期：2026-12-30  
状态：✅ 实现完成并验收（commit 1108ee1，验收见 §10）

对应 PRD 里程碑 M4：**进度同步 + 多设备**。契约在实现验收后落入 `docs/API.md`，错误码见 `docs/ERROR_CODES.md`（30xxx 段首次启用）。

## 0. 背景与设计问题

端侧（tilo-android）离线优先：FSRS 调度、跟读评测、错词入库全部本地算，服务端**只存状态快照**（PRD §8 非目标：不做服务端 FSRS 调度与打分）。M4 的难点不在算，而在「离线多端怎么把一堆终态快照收敛成一致」：

| # | 问题 | 本设计的选择（待确认） |
|---|---|---|
| Q1 | 增量同步用什么游标？ | **服务端单调 rev**（每用户递增），不依赖客户端时钟/本地时间戳排序 |
| Q2 | 两台设备都改了同一条怎么办？ | **按条目 LWW**，比较客户端 `updated_at`；输方收到 `stale` + 服务端当前行 |
| Q3 | 删除怎么传播？ | **tombstone**（`deleted=1` 行保留并随 pull 下发），MVP 不做 GC |
| Q4 | 条目键跨内容包重建是否稳定？ | `word` 用 lemma（稳定）；`sentence` 用**内容指纹** `sha256(en)[:16]`（§3.2）；不做 lesson 条目 |

## 1. 目标与范围

| 做 | 不做 |
|---|---|
| `progress` 表（用户 × 条目终态快照）+ 服务端 `rev` 单调版本 + tombstone | 服务端 FSRS 排程/评分计算、字段级自动合并（CRDT） |
| `POST /api/v1/sync/progress` 批量推送（幂等，返回 applied/stale + rev） | 事件流/操作日志（只存终态，不存历史每一步） |
| `GET /api/v1/sync/progress?since=<rev>` 增量拉取 + 分页（新设备全量恢复 = since=0） | 实时推送（WebSocket/SSE）、进度导出 |
| 错误码 30xxx 段启用（30001–30003） | 设备列表 / 远程登出等设备管理（D3 确认不做） |
| 条目类型只做 `word` + `sentence`（D1 确认） | `lesson` 课程进度条目（可由 sentence 记录派生，不单独建） |
| 依赖 M1 的 JWT 鉴权与 M2/M3 的内容库 | 内容包版本联动（进度键不随内容版本失效，见 §3.2） |

## 2. 总体架构

```mermaid
flowchart LR
    subgraph client[tilo-android（离线优先）]
        ROOM[(Room 本地进度\n单一真相源)]
        SYNCQ[同步队列\n待推变更]
        NET[Ktor Client]
    end

    subgraph server[tilo-server（M4 新增）]
        MW[JWT 中间件\nsub=user_id]
        POST[POST /api/v1/sync/progress\n批量推送]
        GET[GET /api/v1/sync/progress\n增量拉取]
        SVC[sync.Service\nLWW 裁决 + rev 分配]
        DB[(SQLite\nprogress 表)]
    end

    ROOM --> SYNCQ --> NET
    NET -- push --> MW --> POST --> SVC --> DB
    NET -- pull since=cursor --> MW --> GET --> DB
    SVC -- results(applied/stale) --> NET
    GET -- items + next_cursor --> NET
    NET --> ROOM
```

核心思路：

- **推送只报变更、拉取只要增量**：客户端维护待推队列（脏条目）+ 一个 `sync_cursor`；push 提交变更并拿到裁决结果，pull 从游标往后翻页。两者可任意顺序交错，直到「队列空 且 has_more=false」即收敛。
- **服务端只做裁决和记账**：不解释 `fsrs_state`/`read_scores` 内部结构（客户端 schema 演进不被服务端卡死），只校验外壳（类型白名单、大小、时间）。
- **游标与冲突解耦**：`rev` 只用于「拉什么」，`updated_at` 只用于「谁赢」。

## 3. 数据模型

### 3.1 progress 表

```mermaid
erDiagram
    users ||--o{ progress : owns

    progress {
        int user_id PK
        string item_type PK "word / sentence"
        string item_id PK "条目稳定键（见 3.2）"
        json fsrs_state "word 的 FSRS 卡片状态，其余为空对象"
        json read_scores "跟读记录/最佳分，可为空对象"
        int deleted "0/1 tombstone"
        string updated_at "客户端修改时刻 RFC3339 UTC（LWW 依据）"
        int rev "服务端分配，每用户单调递增（游标依据）"
    }
```

```sql
CREATE TABLE IF NOT EXISTS progress (
  user_id    INTEGER NOT NULL REFERENCES users(id),
  item_type  TEXT    NOT NULL,
  item_id    TEXT    NOT NULL,
  fsrs_state TEXT    NOT NULL DEFAULT '{}',
  read_scores TEXT   NOT NULL DEFAULT '{}',
  deleted    INTEGER NOT NULL DEFAULT 0,
  updated_at TEXT    NOT NULL,
  rev        INTEGER NOT NULL,
  PRIMARY KEY (user_id, item_type, item_id)
);
CREATE INDEX IF NOT EXISTS idx_progress_user_rev ON progress(user_id, rev);
```

- `rev`：事务内 `SELECT COALESCE(MAX(rev),0)+1 FROM progress WHERE user_id=?` 分配（SQLite 单连接，无并发竞争）。只增不减，删除行也只是 `deleted=1` 不释放 rev。
- 老库升级：`CREATE TABLE IF NOT EXISTS` 即可，不动既有表。
- 不用 PRD 草案里的「user_id 单主键」：一个用户多条进度，主键必须带 `(user_id, item_type, item_id)`。

### 3.2 条目类型与稳定键

| item_type | item_id | 语义 | 跨内容重建稳定性 |
|---|---|---|---|
| `word` | `words.id`（lemma，如 `library`） | FSRS 卡片状态 + 单词跟读统计 | ✅ word-atlas 词表 id 稳定 |
| `sentence` | `sha256(en 归一文本)` 前 16 位 hex | 该句学习记录：跟读次数/最佳分/完成标记 | ✅ 句文不变则键不变（**不用自增 id**：ETL 重建会重排 id；D2 确认） |

- `fsrs_state` 示例（客户端 fsrs-kotlin 序列化，服务端不解析）：`{ "due": "...", "stability": 3.2, "difficulty": 5.1, "elapsedDays": 0, "scheduledDays": 1, "reps": 2, "lapses": 0, "state": "Review", "lastReview": "..." }`
- `item_id` 校验：`^[A-Za-z0-9_-]{1,64}$`；`item_type` 白名单；**不校验是否存在于当前内容库**（进度是客户端视角的事实，内容版本升级不应让旧进度变非法）。
- 服务端不解析 JSON 内部字段、不比较内部差异——只按整条 LWW。

## 4. 同步协议

### 4.1 游标与分页语义

- 游标 = 上次已消费的最大 `rev`（客户端按账号持久化，初始 0）。
- `GET ?since=<rev>` 返回 `rev > since` 的行，按 `rev ASC`；`next_cursor` = 本页最后一条的 rev（无数据时 = since），`has_more` 表示还有下一页。
- 客户端应用完本页才推进游标；中途崩溃重拉本页（幂等，因为条目是终态）。
- 服务端不保存「客户端游标」状态，无会话；客户端卸载重装 since=0 全量恢复。

### 4.2 POST /api/v1/sync/progress — 批量推送（JWT）

请求：

```json
{
  "items": [
    {
      "item_type": "word",
      "item_id": "library",
      "fsrs_state": { "due": "2026-12-31T08:00:00Z", "stability": 3.2, "state": "Review" },
      "read_scores": { "attempts": 4, "best": 92, "last": 88 },
      "deleted": false,
      "updated_at": "2026-12-30T09:11:02Z"
    }
  ]
}
```

约束：`items` 1–200 条；`fsrs_state`/`read_scores` 为 JSON 对象，序列化后各 ≤ 4KB；整体受既有 1MB 请求体上限约束；`updated_at` 必填 RFC3339 UTC；`deleted` 缺省 false；缺省 `fsrs_state`/`read_scores` 时保持服务端现值（部分更新外壳，不触碰另一字段——以客户端实际发送的字段为准）。

响应 `200`：

```json
{
  "ok": true,
  "data": {
    "results": [
      { "item_type": "word", "item_id": "library", "status": "applied", "rev": 17, "updated_at": "2026-12-30T09:11:02Z" },
      { "item_type": "sentence", "item_id": "9f2c1a7be3d04c55", "status": "stale", "rev": 15, "updated_at": "2026-12-30T09:30:00Z",
        "item": { "item_type": "sentence", "item_id": "9f2c1a7be3d04c55", "fsrs_state": {}, "read_scores": {"attempts":3,"best":80}, "deleted": false, "updated_at": "2026-12-30T09:30:00Z", "rev": 15 } }
    ],
    "server_time": "2026-12-30T09:40:00Z"
  }
}
```

逐条裁决规则：

1. 行不存在 → 插入，`status=applied`，分配新 rev。
2. 行存在且 `incoming.updated_at > stored.updated_at` → 覆盖（含 `deleted` 状态），分配新 rev，`applied`。
3. 行存在且 `incoming.updated_at == stored.updated_at` → 若内容（按外壳字段）一致则**幂等 no-op**：`applied` 但 **rev 不变**；内容不一致则保留服务端现有（`stale`）。
4. 行存在且 `incoming.updated_at < stored.updated_at` → 不改库，返回 `stale` + 服务端当前行 `item`，客户端直接覆盖本地。

- 批内同 `(item_type,item_id)` 重复出现：按出现顺序逐条评估（后一条与已写入的前一条比较），不做预合并。
- 服务端时钟防护：`updated_at > server_time + 5min` 视为客户端时钟异常，该条拒绝（`30001`，`details` 指明 index/field）；过去时间不设下限。
- 推送响应**不返回游标**：`rev` 只随条目给出；游标只由 pull 推进（避免跳过其他设备的未拉取行）。自己推送的行会出现在后续 pull 里（回声），客户端按 `(updated_at, rev)` 比较后幂等跳过。

### 4.3 GET /api/v1/sync/progress?since=&limit= — 增量拉取（JWT）

| 参数 | 必填 | 说明 |
|---|---|---|
| `since` | 否 | 游标，非负整数，缺省 0（全量恢复）；非数字/负数 → `30002` |
| `limit` | 否 | 默认 200，范围 1–500；越界 → `30002` |

响应 `200`：

```json
{
  "ok": true,
  "data": {
    "items": [
      { "item_type": "word", "item_id": "library", "fsrs_state": { }, "read_scores": { }, "deleted": false,
        "updated_at": "2026-12-30T09:11:02Z", "rev": 17 }
    ],
    "next_cursor": 17,
    "has_more": false
  }
}
```

- 输出含 tombstone（`deleted=true`）：客户端删除本地行，但保留「已消费到 rev」语义——后续重新学同一个词是新的 `updated_at`，会作为新行推上来。
- 无数据：`items: []`，`next_cursor = since`，`has_more: false`。

### 4.4 错误码（30xxx 首次启用）

| code | HTTP | message | 场景 |
|---|---|---|---|
| 30001 | 400 | invalid sync item | 条目外壳校验失败：item_type 不在白名单 / item_id 不合法 / updated_at 缺失或格式错或超前 5 分钟 / JSON 字段超 4KB / deleted 非布尔；`details` 为 `[{index, field, message}]` |
| 30002 | 400 | invalid cursor | `since` 或 `limit` 非法（非数字、负数、超上限） |
| 30003 | 400 | batch too large | `items` 为空或超过 200 条 |

无 token → 既有 `10004/10005`；未匹配路径仍 `40001`。

### 4.5 端侧同步流程

```mermaid
sequenceDiagram
    participant A as 设备 A
    participant S as tilo-server
    participant B as 设备 B

    Note over A: 离线学习产生变更 → 写本地 + 入待推队列
    A->>S: POST /sync/progress（≤200/批）
    S-->>A: results（applied/stale + rev）
    Note over A: stale → 用服务端行覆盖本地；applied → 从队列移除
    B->>S: GET /sync/progress?since=cursorB
    S-->>B: 增量行 + next_cursor
    Note over B: 按 rev 应用，游标推进
    B->>S: POST /sync/progress（本地新变更）
    S-->>B: applied / stale
    A->>S: GET /sync/progress?since=cursorA（拉到 B 的变更）
    S-->>A: 增量行 + next_cursor
```

收敛条件：待推队列为空 且 拉取 `has_more=false`。同步时机由客户端决定（登录后、前台恢复、Wi-Fi 下、手动按钮），服务端无推送。

## 5. 冲突与边界说明

- **为什么用客户端 `updated_at` 而不是服务端到达顺序**：离线设备可能几天后才上线，到达顺序会把旧状态覆盖到新状态上；用「修改时刻」更接近真实因果。代价是依赖设备时钟，故有 §4.2 的 +5min 防护，且客户端联网时应以 `server_time` 校准。  
- **为什么不合并 FSRS 字段**：FSRS 状态是单调推进的状态机，逐字段 merge 需要服务端理解调度语义（明确非目标）；LWW 输方直接接受赢家快照，复习结果由端侧下一轮重新计算即可。
- **为什么不把 `content_version` 写进进度键**：内容升级不应让进度失效；稳定键（§3.2）已把「内容相同」和「版本号」解耦。
- **tombstone 增长**：MVP 每个删除行只占一行，量级 ≤ 用户学习条目数；GC（如 90 天后按 `deleted=1 AND updated_at < …` 清理）留作后续，不影响协议。
- **多用户隔离**：所有查询/写入都带 `user_id = JWT.sub`，跨用户不可见（验收项含越权断言）。

## 6. 模块与文件规划

```
internal/sync/
└── progress.go      # Handler(List/Pull + Push) + 裁决逻辑（LWW + rev 分配）
internal/store/
└── store.go         # migrations 追加 progress 表 + idx_progress_user_rev
internal/errs/
└── errors.go        # ErrSyncItemInvalid(30001) / ErrSyncCursor(30002) / ErrSyncBatchTooLarge(30003)
cmd/server/main.go   # 2 行路由（JWT 包裹）
docs/API.md          # 新增 §5「学情同步模块（M4）」
docs/ERROR_CODES.md  # 30xxx 段启用登记
```

- 无第三方依赖新增（沿用 database/sql + SQLite；时间解析用标准库 `time.RFC3339`）。
- 端侧（tilo-android M4）不在本仓库范围，但本设计的所有契约（稳定键、字段名、同步流程）按客户端可实现性反向约束（见 §9 D1/D2）。

## 7. 验收标准

1. 迁移：老库启动自动建 progress 表 + 索引；重跑幂等；users/refresh_tokens/内容表不受影响。
2. push → pull 全链路：A 设备批量推 250 条（两批：200+50）→ B 设备 `since=0` 拉全（分页连续、无重复无遗漏）；A 改 1 条 → B 增量拉只返回 1 条；B 用旧 `updated_at` 推同一条 → 返回 `stale` 且带服务端当前行，库里仍为赢家；`deleted=true` 传播到另一端。
3. 幂等：同 payload 重推，`applied` 且 rev 不变；分页中 `has_more/next_cursor` 语义正确（含空结果返回 `since`）。
4. 隔离：用户 B 的 pull 看不到用户 A 的行；无 token → 401 `10004`。
5. 错误路径：30001（类型/键/时间/字段超限/未来时间）、30002（since/limit）、30003（空批/超 200）全部按信封返回，`details` 含 index/field。
6. 时钟防护：`updated_at` 超前 server_time > 5min 被拒；正常过去时间正常写入。
7. `gofmt -l .` 为空、`go vet ./...`、`go build ./...`、`docker build` 通过；容器端到端断言全过；API.md §5 / ERROR_CODES.md 30xxx / PRD 里程碑 / DESIGN_M4 §10 验收记录同步。

## 8. 实现顺序（建议）

1. store 迁移 + errs 30001–30003（编译通过）
2. POST push（裁决 + rev 分配）→ 单测/接口测
3. GET pull（游标分页 + 全量恢复）
4. 容器端到端跑 §7 全项
5. 文档 + 两段提交（代码；里程碑/验收记录引用 commit hash）

## 9. 已确认决策（2026-12-30）

| # | 决策 | 结论 |
|---|---|---|
| D1 | 同步条目范围 | `word` + `sentence`（FSRS 卡片 + 跟读记录）；不单独建 `lesson` 条目 |
| D2 | `sentence` 稳定键 | 内容指纹 `sha256(en 归一)[:16]`（不用自增 id） |
| D3 | 设备管理 | 不做（多端同步本身即满足 M4；无 devices 表、无远程登出） |
| D4 | 时钟防护 | `updated_at` 超前 server_time > 5min 拒绝（`30001`） |
| D5 | `read_scores` 语义 | opaque JSON：服务端只校验「是 JSON 对象且 ≤4KB」，不解析结构 |

### 变更记录

| 版本 | 日期 | 变更 |
|---|---|---|
| v0.1 | 2026-12-30 | 初稿：rev 游标 + 按条 LWW + tombstone + 稳定键 + 30001–30003 |
| v0.2 | 2026-12-30 | 按 D1–D5 定稿：条目收敛为 word + sentence；删 lesson 键与设备管理；时钟防护/opaque JSON 落定 |

## 10. 验收记录（2026-12-30 实测，commit 1108ee1）

容器（`tilo-server` 镜像，`-v data:/app/data`，18080）跑端到端脚本 `~/.hermes/cache/scratch/tilo-m4-e2e.py`：**58 项断言全过**。

| 项 | 结果 |
|---|---|
| 1. 迁移 | ✅ 老库启动自动建 `progress` 表 + `idx_progress_user_rev`；`users` / `words`(7,298) / `lessons`(1,508) 等既有表不受影响；容器多次重启幂等 |
| 2. push→pull 全链路 | ✅ 用户 A 分批推 250 条（200+50）rev=1..250；`since=0&limit=100` 分 3 页拉全（无重复无遗漏、`has_more/next_cursor` 正确）；改 1 条 → rev=251，增量拉只回 1 条；旧 `updated_at` 重推 → `stale` + 服务端当前行（rev 仍 251、库不变）；`deleted=true` 传播（rev=252）并可复活（rev=253） |
| 3. 幂等 | ✅ 同内容同时间戳重推 → `applied` 且 rev 不变、不新增行；`since=250` 空结果 `next_cursor=250, has_more=false`；批内同条目按出现顺序逐条评估（rev+1）最终态胜出 |
| 4. 隔离与鉴权 | ✅ 用户 B `since=0` 看不到 A 的任何行；B 首条 rev 从 1 起（每用户独立）；A 全量拉不到 B 的条目；无 token push/pull 均 401 `10004` |
| 5. 错误路径 | ✅ 空批/201 条 → 30003；13 类壳校验（item_type 非法/大写、item_id 字符/超长、updated_at 缺失/格式/超前 10min、fsrs/read_scores 非对象/超 4KB、deleted 非布尔）→ 30001 且 `details[{index,field,message}]` 定位正确、多条错误一次收集；字段类型错（item_type=123）→ 40000；校验失败零写入；since/limit 5 类非法 → 30002 |
| 6. 时钟与外壳语义 | ✅ `updated_at` +4min 接受、+10min 拒（30001）；缺省 `fsrs_state`/`read_scores` 的更新保留服务端现值（部分更新）；新插入缺省值 `{}`/`{}`/`deleted=false`；响应带 `server_time` |
| 7. 回归 | ✅ M3 `lessons?cefr=a1&limit=2`、`content/version`、M2 `words/library` 正常；`gofmt -l .` 空、`go vet`/`go build`/`docker build` 通过 |

实现说明（与设计稿的微小差异，均为收敛细节，未改契约）：
- `updated_at` 入参接受任意 RFC3339 偏移（如 `+08:00`），服务端统一转 UTC 秒级存储后再比较（契约仍是「RFC3339 UTC 语义」）
- 新插入时 `deleted` 缺省为 false；推送缺省 `fsrs_state`/`read_scores`/`deleted` 均视为「保持服务端现值」（新建即默认值），等价于设计稿 §4.2 的部分更新外壳
- 幂等判定按生效值（缺省字段取服务端现值后的紧凑 JSON）比较；`stale` 回传的 `item` 与 pull 条目同构
- 路由别名：包 `internal/sync` 名与标准库 `sync` 同名，`main.go` 导入为 `progresssync`
- 端到端脚本放 scratch（不入库），其中 rev 精确断言依赖新注册用户（每用户 rev 从 1 起）
