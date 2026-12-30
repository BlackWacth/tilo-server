# Tilo Server — 服务端 PRD

版本：v0.1（草案）  
日期：2026-12-29  

> **当前进度**：M1 ✅ 已完成 · M2 ✅ 已完成（2026-12-29）· M3 ✅ 已完成（2026-12-30）· M4 ✅ 已完成（2026-12-30）—— 详细状态与产出见 §9 里程碑表（每次任务结束更新）。

## 1. 定位

Tilo 是「以句子为中心」的英语学习 App：每屏一句真实例句，点击任意单词查看详细释义，核心目标是**读出来、说出来**（跟读 + 发音评测）。

tilo-server 的职责是**内容分发 + 账号体系 + 学情同步**，不是计算中心。重计算（ASR 转写、发音对比、FSRS 调度）全部在端侧完成，服务端只接收结果。

## 2. 技术选型

| 项 | 选择 | 理由 |
|---|---|---|
| 语言 | Go 1.22+ | 成熟、部署简单（单二进制）、并发模型适合 IO 型服务 |
| Web 框架 | chi（或标准库 net/http + chi router） | 轻量、生态成熟、中间件友好 |
| 数据库 | SQLite（起步）→ PostgreSQL（上量后） | 起步零运维；用 database/sql 抽象，切换成本低 |
| ORM | sqlc 或 GORM | sqlc 编译期生成 SQL 绑定，类型安全 |
| 认证 | JWT（access + refresh）+ bcrypt 密码哈希 | 无状态、移动端友好 |
| 词形还原 | 构建期预计算 lemma 索引（yelnatz/lemmatizer 或自建规则表） | 运行时点词查询只查表 |
| 部署 | Docker + docker-compose | 与 NAS 现有体系一致 |

## 3. 总体架构

```mermaid
flowchart LR
    subgraph build[构建期（离线 ETL，非服务）]
        A[word-atlas.json\n7298 词 / 14600 例句] --> B[ETL 管道]
        B --> C[(SQLite 内容库\nwords / sentences / lemma_index)]
        B --> D[音频清单\nuk/us/ex mp3 + hash]
        C --> E[版本化内容包 vN]
    end

    subgraph server[tilo-server（运行时）]
        API[chi HTTP API] --> AUTH[auth: 注册/登录/JWT]
        API --> LOOKUP[GET /lookup\nlemma 归一 → 查词]
        API --> SENT[GET /sentences\n按 CEFR/topic/句长筛选]
        API --> SYNC[POST /sync/progress\n学情与分数上报]
        API --> PKG[GET /packages/latest\n内容包版本与差量]
        AUTH --> DB[(users / progress)]
        LOOKUP --> C2[(内容库)]
    end

    APP[tilo-android] -- HTTPS --> server
    E -.产出内容包.-> PKG
```

## 4. 注册 / 登录流程

```mermaid
sequenceDiagram
    participant App as tilo-android
    participant S as tilo-server

    rect rgb(240, 248, 255)
    note over App,S: 注册
    App->>S: POST /api/v1/auth/register {username, email, password}
    S->>S: 校验唯一性 + bcrypt(12) 哈希
    S-->>App: 201 {user_id, access_token, refresh_token}
    end

    rect rgb(240, 255, 240)
    note over App,S: 登录
    App->>S: POST /api/v1/auth/login {email, password}
    S->>S: bcrypt 比对
    S-->>App: 200 {access_token(15min), refresh_token(30d), user}
    end

    rect rgb(255, 248, 240)
    note over App,S: 认证请求 / 刷新
    App->>S: GET /api/v1/... (Authorization: Bearer <access>)
    S-->>App: 200 / 401
    App->>S: POST /api/v1/auth/refresh {refresh_token}
    S-->>App: 200 {access_token, refresh_token（旋转）}
    end
```

- 密码：bcrypt cost 12；登录失败统一返回 401，不区分「用户不存在 / 密码错」
- refresh token 旋转 + 服务端登记（revoke 表），支持登出与多设备踢下线
- access token payload：`sub`, `exp`, `iat`；不做复杂权限模型（MVP 单角色）
- 游客模式：端侧可离线学习，注册/登录仅用于云端进度同步，不阻塞核心流程

## 5. API 设计（v1）

| 方法 | 路径 | 认证 | 说明 |
|---|---|---|---|
| POST | /api/v1/auth/register | - | 注册 |
| POST | /api/v1/auth/login | - | 登录 |
| POST | /api/v1/auth/refresh | - | 刷新 access token |
| GET | /api/v1/words/{id} | ✅ | 词条详情（义项/例句/搭配/词族） |
| GET | /api/v1/lookup?text=borrowed | ✅ | lemma 归一后查词；未命中返回 404 + 建议 |
| GET | /api/v1/sentences?cefr=a2&topic=daily&len_max=12&limit=50 | ✅ | 句子流列表（分页） |
| GET | /api/v1/content/version | ✅ | 内容包版本摘要（manifest 载入内存） |
| GET | /api/v1/content/manifest | ✅ | 差量文件清单（db + 14,596 条音频 sha256） |
| GET | /api/v1/lessons?cefr=a1&after=50&limit=50 | ✅ | 课程列表（游标分页） |
| GET | /api/v1/lessons/{code}/sentences | ✅ | 按课拉取句子 |
| POST | /api/v1/sync/progress | ✅ | 上报学习/跟读分数/FSRS 状态快照 |
| GET | /api/v1/sync/progress | ✅ | 拉取云端进度（多设备） |
| GET | /audio/{uk\|us}/{word}.mp3 | - | 单词发音静态分发（immutable；例句走端侧 TTS） |
| GET | /content/db | - | content.db 内容包下载 |
| GET | /content/audio-pron.zip | - | 发音整包 uk+us（设置页一键下载） |

## 6. 数据模型

```mermaid
erDiagram
    users ||--o{ progress : has
    words ||--o{ sentences : "source of"
    words ||--o{ lemma_index : "target of"
    lessons ||--o{ sentences : "lesson_id"

    users {
        int id PK
        string email UK
        string username
        string password_hash
        datetime created_at
    }
    refresh_tokens {
        int id PK
        int user_id FK
        string token_hash
        datetime expires_at
        bool revoked
    }
    words {
        string id PK
        string w
        string uk_ipa
        string us_ipa
        json senses
        json collocations
        json family
        string tip
        string cefr
        string topic
    }
    sentences {
        int id PK
        string en
        string zh
        string source_word_id FK
        string cefr
        int len_words
        string audio_ref
    }
    lemma_index {
        string surface PK
        string word_id FK
    }
    lessons {
        int id PK
        string code UK
        string title
        string cefr
        string topic
        int order_idx
        int sentence_count
    }
    progress {
        int user_id PK
        string item_type
        string item_id
        json fsrs_state
        json read_scores
        datetime updated_at
    }
```

## 7. word-atlas 集成（ETL）

1. 拉取 `data/word-atlas.json`（7,298 词，CC BY 4.0，需署名）
2. 例句平铺生成 `sentences` 表：~14,600 句，标注来源词 / CEFR / 句长
3. 用 lemmatizer 生成 `lemma_index`（borrowed→borrow, books→book …），含小写归一
4. 单词发音按 `audio/{uk,us}/{word}.mp3` 整理（例句音频不采用，走端侧 TTS）+ 生成带 sha256 的 manifest（version 由内容哈希推导）
5. 内容包版本化：`content.db`（只读内容四表）+ `manifest.json` + `audio-pron.zip`，客户端按 version/manifest 做全量替换（db）与文件级差量（音频）
6. 课程规划：按 `(cefr, topic)` 分组、句长升序、每课 10 句生成 `lessons` 表 + 按课加载 API
7. 授权合规：数据集与音频 CC BY 4.0 → app 内「关于」页加署名

## 8. 非目标（MVP 明确不做）

- ❌ 服务端发音打分（端侧完成）
- ❌ 服务端 FSRS 调度（端侧算，服务端只存快照）
- ❌ 云端 TTS 实时合成（固定语料全部预生成）
- ❌ 社交 / 排行榜

## 9. 里程碑

| 阶段 | 交付 | 状态 |
|---|---|---|
| M1 | 工程骨架 + 注册/登录 + JWT 中间件 + Dockerfile | ✅ 完成（2026-12-29，commit df6a59b；含统一信封/错误码标准/API.md 对接文档；M1 交付的是 JWT 签发，拦截中间件随 M2 上线） |
| M2 | ETL 跑通 word-atlas 导入 + lookup/sentences API | ✅ 完成（2026-12-29：ETL 覆盖率 93.9%，words/lookup/sentences + JWT 鉴权容器实测全过；设计见 docs/DESIGN_M2.md §9 验收记录，契约见 docs/API.md §3） |
| M3 | 内容包版本化 + 音频分发 + 课程规划 | ✅ 完成（2026-12-30，commit 0d58ae3；设计见 docs/DESIGN_M3.md §9 验收记录：音频 uk/us 各 7,298 文件 sha256 抽验 100/100 一致、content.db 9MB / manifest version `2c215e0f4047` / pron.zip 120MB、lessons 1,508 课、容器端到端 35 项断言全过；契约见 docs/API.md §4） |
| M4 | 进度同步 + 多设备 | ✅ 完成（2026-12-30，commit 1108ee1；设计+验收见 docs/DESIGN_M4.md §10：progress 表 + 每用户 rev 游标 + 按条 LWW + tombstone，条目 word/sentence（句键内容指纹），POST/GET /api/v1/sync/progress，错误码 30001–30003；容器端到端 58 项断言全过；契约见 docs/API.md §5） |

状态约定：⬜ 未开始 → 🔨 进行中 → ✅ 完成（写明完成日期与关键产出/commit；状态只在任务真正验收后改 ✅）。

## 10. 目录结构

```
tilo-server/
├── cmd/server/main.go
├── internal/
│   ├── api/        # 统一信封 + 中间件（日志/panic/JWT）
│   ├── auth/       # 注册/登录/JWT/bcrypt
│   ├── word/       # /words/{id}、/lookup
│   ├── sentence/   # /sentences 句子流
│   ├── lesson/     # /lessons 课程列表、按课句子（M3）
│   ├── content/    # manifest 加载 + version/manifest + 音频/content.db/pron.zip 静态分发（M3）
│   ├── sync/       # /sync/progress 推送/拉取（M4：rev 游标 + LWW + tombstone）
│   ├── etl/        # 构建期导入 + 课程生成 + 内容包打包（go run ./internal/etl -with-audio）
│   ├── errs/       # 业务错误码
│   └── store/      # SQLite 迁移与仓库层
├── scripts/        # fetch-atlas.sh（词库）、fetch-audio.sh（uk/us 音频）
├── docs/PRD.md
├── Dockerfile
├── docker-compose.yml
└── go.mod
```
