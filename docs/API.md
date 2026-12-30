# Tilo Server API 对接文档（v1）

版本：v1（覆盖 M1–M4）  
更新：2026-12-30

本文档是客户端对接的唯一依据。每个模块启动时在此追加对应章节，格式不变。

## 1. 基础约定

| 项 | 值 |
|---|---|
| Base URL | 现网 `https://tilo.sowhat.vip/api/v1`（自建：`http(s)://<host>:<port>/api/v1`） |
| 传输格式 | JSON（`Content-Type: application/json; charset=utf-8`） |
| 请求体上限 | 1 MB，超限返回 `40000` |
| 时间格式 | UTC 秒级 RFC3339，如 `2026-12-29T08:00:00Z` |
| 编码 | UTF-8 |

### 1.1 请求规范（GET / POST 怎么发、token 怎么带）

对接先看这一节。所有接口 = **HTTP 方法 + URL + 请求头 +（POST 才有）JSON body**，响应统一信封（§1.2）。

**URL 组成**

```
https://tilo.sowhat.vip/api/v1 + 路径 + ?query
例：https://tilo.sowhat.vip/api/v1/lessons?cefr=a1&limit=50
    https://tilo.sowhat.vip/api/v1/words/library        （{id} 直接替换为值）
```

**固定请求头**

| 请求头 | 何时必填 | 值 |
|---|---|---|
| `Authorization` | **需认证的接口（GET、POST 一样要）** | `Bearer <access_token>`（`Bearer` 后一个空格；`<access_token>` 是 register/login/refresh 响应 `data.tokens.access_token`） |
| `Content-Type` | POST 且带 body | `application/json; charset=utf-8` |
| `Accept` | 可选 | `application/json` |

哪些接口要带 `Authorization`、哪些公开：见 §1.3 路由表。**token 只放请求头，不放 URL query、不用 Cookie。**

**GET 请求（无 body，参数在路径/query 里，必须带 token）**

```http
GET /api/v1/words/library HTTP/1.1
Host: tilo.sowhat.vip
Authorization: Bearer eyJhbGciOi...<access_token>
```

```bash
curl -H "Authorization: Bearer <access_token>" \
  'https://tilo.sowhat.vip/api/v1/words/library'
```

**POST 请求（JSON body；公开接口如登录不带 token）**

```http
POST /api/v1/auth/login HTTP/1.1
Host: tilo.sowhat.vip
Content-Type: application/json; charset=utf-8

{"username":"hunter","password":"passw0rd"}
```

**POST 请求（需认证接口：同时带 token 和 Content-Type）**

```http
POST /api/v1/sync/progress HTTP/1.1
Host: tilo.sowhat.vip
Authorization: Bearer <access_token>
Content-Type: application/json; charset=utf-8

{"items":[{"item_type":"word","item_id":"library","updated_at":"2026-12-30T09:11:02Z"}]}
```

**token 从哪来、怎么续**

1. `POST /api/v1/auth/register` 或 `/auth/login` → 响应 `data.tokens.access_token`（15 分钟）+ `data.tokens.refresh_token`（30 天）
2. 收到 `401` 且 `error.code` 为 `10004`/`10005` → `POST /api/v1/auth/refresh` 传 refresh token 换新的一对（旧 refresh 立即作废）
3. 刷新失败（`10004/10005/10006`）→ 跳登录页

**常见对接错误**：GET 忘了带 `Authorization`（→ 401 `10004`）；`Bearer` 漏空格或多了 `Bearer:`；把 token 拼进 URL；POST 漏 `Content-Type`（服务端用 JSON 解码，可能报 `40000`）；把 `refresh_token` 当 access token 用（`10004`）。

### 1.2 统一响应信封

**所有**接口（含错误）都返回如下信封，客户端只需解析 `ok` 字段即可分支：

```json
// 成功
{
  "ok": true,
  "data": { ... }        // 各接口定义，见下文
}

// 失败
{
  "ok": false,
  "error": {
    "code": 10003,        // 业务错误码，客户端据此分支，见 docs/ERROR_CODES.md
    "message": "validation failed",
    "details": [ ... ]    // 可选，字段级明细（目前仅 10003 校验错误使用）
  }
}
```

HTTP 状态码与 `error.code` 一一对应（映射关系见错误码文档），客户端可任选其一判断，但**业务分支必须用 `code`**（HTTP 层中间件/代理可能改写状态码）。

### 1.3 认证方式

需要认证的接口（M2 起出现）在请求头携带 access token：

```
Authorization: Bearer <access_token>
```

- access token 有效期 **15 分钟**（`tokens.expires_in` 返回确切秒数）
- refresh token 有效期 **30 天**，一次一用（rotation）：每次刷新旧 token 立即作废并签发全新一对
- 客户端建议：收到 `10004/10005/10006` 时用 refresh token 调 `/auth/refresh`；刷新失败则跳转登录页

**哪些接口要带 token**：GET 和 POST **一样都要带**（不是只有写接口要）；token 只走 `Authorization` 请求头，不放 URL query。

| 路由 | 认证 |
|---|---|
| `POST /api/v1/auth/register`、`/login`、`/refresh`、`/logout` | 无 |
| `GET /healthz` | 无 |
| `GET /api/v1/words/{id}`、`/lookup`、`/sentences`、`/lessons`、`/lessons/{code}/sentences` | **JWT（GET 也要）** |
| `GET /api/v1/content/version`、`/content/manifest` | **JWT（GET 也要）** |
| `POST /api/v1/sync/progress`、`GET /api/v1/sync/progress` | **JWT（GET 也要）** |
| `GET /audio/{kind}/{file}`、`GET /content/db`、`GET /content/audio-pron.zip` | 无（公开静态资产，见 §4.3） |

## 2. Auth 模块（/auth）

### 2.1 字段规则

| 字段 | 规则 |
|---|---|
| `username` | 3–32 位，仅字母/数字/下划线（`^[A-Za-z0-9_]{3,32}$`），不区分大小写唯一 |
| `password` | 8–16 位（产品要求），任意可见字符 |

### 2.2 POST /auth/register — 注册

注册成功直接签发 token，无需再调登录。

请求：

| 字段 | 类型 | 必填 | 规则 |
|---|---|---|---|
| `username` | string | ✅ | 3–32 位，仅字母/数字/下划线（见 §2.1） |
| `password` | string | ✅ | 8–16 位 |

```json
{ "username": "hunter", "password": "passw0rd" }
```

响应 `201`：

```json
{
  "ok": true,
  "data": {
    "user": { "id": 1, "username": "hunter", "created_at": "2026-12-29T08:00:00Z" },
    "tokens": {
      "access_token": "<JWT>",
      "token_type": "Bearer",
      "expires_in": 900,
      "refresh_token": "<64位hex>"
    }
  }
}
```

错误：

| code | 场景 |
|---|---|
| `10003` | 字段校验失败，`details` 见下 |
| `10001` | 用户名已被占用 |
| `40000` | 请求体不是合法 JSON |

`10003` 的 details 结构（数组，可同时含多个字段错误）：

```json
"details": [
  { "field": "password", "message": "must be 8-16 characters" }
]
```

### 2.3 POST /auth/login — 登录

请求：

| 字段 | 类型 | 必填 | 规则 |
|---|---|---|---|
| `username` | string | ✅ | 3–32 位，仅字母/数字/下划线（见 §2.1） |
| `password` | string | ✅ | 8–16 位 |

```json
{ "username": "hunter", "password": "passw0rd" }
```

响应 `200`：

```json
{
  "ok": true,
  "data": {
    "user": { "id": 1, "username": "hunter", "created_at": "2026-12-29T08:00:00Z" },
    "tokens": {
      "access_token": "<JWT>",
      "token_type": "Bearer",
      "expires_in": 900,
      "refresh_token": "<64位hex>"
    }
  }
}
```

错误：

| code | 场景 |
|---|---|
| `10002` | 用户名不存在**或**密码错误（统一返回，不区分） |
| `40000` | 请求体不合法 |

### 2.4 POST /auth/refresh — 刷新 token

请求：

```json
{ "refresh_token": "<当前持有的refresh token>" }
```

响应 `200`：

```json
{
  "ok": true,
  "data": {
    "tokens": {
      "access_token": "<新签发的JWT>",
      "token_type": "Bearer",
      "expires_in": 900,
      "refresh_token": "<64位hex，全新的一枚>"
    }
  }
}
```

字段定义与 §2.2 响应中的 `tokens` 完全一致（不含 `user`）。调用成功后**必须丢弃旧 refresh token、保存新返回的一对**（rotation：旧 token 已作废，重放返回 `10006`）。

错误：

| code | 场景 | 客户端建议动作 |
|---|---|---|
| `10004` | refresh token 不存在/格式错 | 跳转登录 |
| `10005` | refresh token 过期（>30 天未活跃） | 跳转登录 |
| `10006` | refresh token 已被作废（已刷新过或已登出；也可能是重放） | 跳转登录 |

### 2.5 POST /auth/logout — 登出

作废指定 refresh token。幂等：作废不存在的 token 也返回成功。

请求：

```json
{ "refresh_token": "<要作废的refresh token>" }
```

响应 `200`：

```json
{ "ok": true, "data": { "revoked": true } }
```

错误：`40000`（请求体不合法）。

### 2.6 GET /healthz — 健康检查（Base URL 之外，无 `/api/v1` 前缀）

无认证。响应 `200`：

```json
{ "ok": true, "data": { "status": "ok", "version": "0.1.0" } }
```

- `version`：服务端**应用版本**（SemVer，每次发版递增，见 docs/CHANGELOG.md）；注意与内容包 `manifest.version`（内容哈希，接口见 §4.1）是两个概念

## 3. 内容模块（/words /lookup /sentences）

三个接口均需认证：请求头带 `Authorization: Bearer <access_token>`（请求示例见 §1.1，路由清单见 §1.3；**GET 也要带**，未携带/失效返回 `10004/10005`）。查询词服务端统一归一：小写 + 剥首尾标点与符号（点词原文 `Borrowed,` 等价于 `borrowed`）。

### 3.1 GET /words/{id} — 词条详情

Path 参数 `id`：词原形（小写）。

响应 `200`：

```json
{
  "ok": true,
  "data": {
    "id": "library",
    "w": "library",
    "uk_ipa": "/ˈlaɪbrəri/",
    "us_ipa": "/ˈlaɪbreri/",
    "senses": [ { "pos": "n.", "zh": "图书馆；藏书室", "en": "A place where people read or borrow books." } ],
    "collocations": [ "public library｜公共图书馆" ],
    "family": [ "librarian (n.)" ],
    "tip": "library是借阅书籍的图书馆…",
    "cefr": "a1",
    "topic": "education",
    "examples": [ { "en": "I borrowed three books from the library after school.", "zh": "放学后，我从图书馆借了三本书。", "audio_ref": "audio/ex/library.mp3" } ]
  }
}
```

说明：`senses`/`collocations`/`family`/`examples` 保证非 null（空时为 `[]`）。`audio_ref` 字段保留以兼容 M2 契约，M3 起**恒为空串**——例句朗读统一走端侧 TTS（单词发音走 §4.3 音频路由）。

错误：

| code | 场景 |
|---|---|
| `20001` | 词条不存在 |

### 3.2 GET /lookup?text=... — 点词查询

Query 参数 `text`：句中点中的 token 原文（服务端做归一化）。

响应 `200`：

```json
{ "ok": true, "data": { "exact": false, "word": { ...同 §3.1 词条结构，不含 examples... } } }
```

- `exact=true`：词表精确命中（text 本身是词条原形）
- `exact=false`：词形还原命中（lemma_index，如 `borrowed→borrow`、`librarian→library`）
- 未收录 → `20002`：**正常业务态**，客户端按 PRD 既定方案走内置虚词词典兜底。已知数据缺口：词表源 word-atlas 不含部分基础词（如 go / work / while），这些词会返回 `20002`

错误：`20002`、`20003`（归一化后 text 为空）。

### 3.3 GET /sentences — 句子流列表

| 参数 | 必填 | 说明 |
|---|---|---|
| `cefr` | 否 | 逗号分隔多值，a1–c2，如 `a1,a2`；非法值返回 `20003` |
| `topic` | 否 | 主题精确匹配 |
| `len_min` / `len_max` | 否 | 按句长（词数）过滤，非负整数 |
| `after` | 否 | 游标：上一页最后一条的 `id` |
| `limit` | 否 | 默认 50，上限 100，越界返回 `20003` |

响应 `200`：

```json
{
  "ok": true,
  "data": {
    "items": [ { "id": 14597, "en": "...", "zh": "...", "source_word_id": "library", "cefr": "a1", "topic": "education", "len_words": 9, "audio_ref": "" } ],
    "next_cursor": 14598
  }
}
```

- `next_cursor` 为 `null` 表示没有更多；翻页传 `after=<next_cursor>`
- 排序固定 `id ASC`；游标分页（非 offset）在内容表重建时不会跳页/重复

错误：`20003`（参数非法）。

## 4. 内容包与课程模块（M3）

除 §4.3 的三条静态资源外，本章接口均需 JWT：请求头 `Authorization: Bearer <access_token>`（写法见 §1.1，POST/GET 传 body 与参数规则同 §1.1）。

### 4.1 内容包版本

内容包由 ETL 构建期生成（`data/content/`：`content.db` + `manifest.json` + `audio-pron.zip`），服务端启动时把 manifest 载入内存。

- `version` = 12 位 hex，由 `sha256(db.sha256 ‖ 排序后的 audio[].sha256)` 推导：任何内容变化必然改变版本号，客户端**只靠 version 判断是否需要更新**
- 服务端未生成 manifest（未跑 `ETL -with-audio` 或文件缺失）时，两个接口均返回 `20004`（503）
- 运行中重跑 ETL 生成新包后需**重启服务**刷新内存 manifest

#### GET /api/v1/content/version — 版本摘要（需 JWT）

响应 `200`：

```json
{
  "ok": true,
  "data": {
    "version": "2c215e0f4047",
    "generated_at": "2026-12-30T02:54:19Z",
    "audio": { "files": 14596, "bytes": 126122090 },
    "packs": [ { "path": "audio-pron.zip", "sha256": "dc3e4f7b…", "bytes": 128314512 } ]
  }
}
```

客户端启动时先拉本接口与本地缓存版本比对：一致→零下载；不一致→再拉同节 /content/manifest 做差量。

#### GET /api/v1/content/manifest — 完整清单（需 JWT）

响应 `200`：

```json
{
  "ok": true,
  "data": {
    "version": "2c215e0f4047",
    "generated_at": "2026-12-30T02:54:19Z",
    "db": { "path": "content.db", "sha256": "3b03d90e…", "bytes": 8945664 },
    "audio": {
      "files": [
        { "path": "audio/uk/library.mp3", "kind": "uk", "sha256": "6b8ee9cd…", "bytes": 8193 }
      ],
      "bytes": 126122090
    },
    "packs": [ { "path": "audio-pron.zip", "sha256": "dc3e4f7b…", "bytes": 128314512 } ]
  }
}
```

- 清单约 2.7MB（14,596 个发音文件），仅在版本变化时拉取
- `audio.files[].path` 相对服务端 `data/` 目录，也可直接拼静态路由：`audio/uk/library.mp3` → `GET /audio/uk/library.mp3`（§4.3）
- 客户端对比本地文件 sha256 → **只下载缺失/变化文件**；`db.sha256` 变化则全量替换本地 content.db（`GET /content/db`）

错误：`20004`。

### 4.2 课程规划（需 JWT）

课程由 ETL 按 `(cefr, topic)` 分组、组内 `len_words ASC, id ASC` 排序、每课固定 10 句生成（共 1,508 课；规模与分组见 PRD 里程碑）。

#### GET /api/v1/lessons — 课程列表

| 参数 | 必填 | 说明 |
|---|---|---|
| `cefr` | ✅ | 单值 `a1`–`c2`（小写，忽略首尾空格）；缺省或非法返回 `20003` |
| `topic` | ❌ | 主题精确匹配 |
| `after` | ❌ | 游标：上一页最后一条的 `order_idx`（非负整数，非法返回 `20003`） |
| `limit` | ❌ | 默认 50，范围 1–100，越界返回 `20003` |

响应 `200`：

```json
{
  "ok": true,
  "data": {
    "items": [
      { "code": "a1-arts-01", "title": "arts · A1 · 01", "cefr": "a1", "topic": "arts", "order_idx": 1, "sentence_count": 10 }
    ],
    "next_cursor": 50
  }
}
```

- 排序固定 `order_idx ASC`（同 cefr 内按 topic 字母序连续编号）
- `next_cursor` 为 `null` 表示没有更多；翻页传 `after=<next_cursor>`

错误：`20003`。

#### GET /api/v1/lessons/{code}/sentences — 按课拉取句子

Path 参数 `code`：课程编码（如 `a1-arts-01`，大小写不敏感）。

响应 `200`：

```json
{
  "ok": true,
  "data": {
    "lesson": "a1-arts-01",
    "items": [
      { "id": 14597, "en": "...", "zh": "...", "source_word_id": "library", "cefr": "a1", "topic": "arts", "len_words": 7, "audio_ref": "" }
    ]
  }
}
```

- `items` 按 `lesson_order ASC` 有序，条数等于该课 `sentence_count`（≤10）
- 字段结构与 §3.3 一致；`audio_ref` 恒为空串（例句朗读走端侧 TTS）
- 端侧缓存后可离线复习；下一课按需拉取

错误：`20005`（课程不存在）。

### 4.3 静态资源（公开，**无 JWT**，路径**无** `/api/v1` 前缀）

音频与内容包是公开资产（上游即公开下载），且 `immutable` 强缓存与 `Authorization` 头互斥，故这三条路由不鉴权；错误仍返回统一信封。

| 接口 | 说明 |
|---|---|
| `GET /audio/{kind}/{file}` | 单词发音：`kind` ∈ `uk` / `us`，`file` = `<word_id>.mp3`（`word_id` 仅 `[a-z0-9-]`）。`Content-Type: audio/mpeg`，支持 Range |
| `GET /content/db` | `content.db` 内容数据包（约 9MB），`Content-Type: application/octet-stream` |
| `GET /content/audio-pron.zip` | 发音整包 uk+us（约 120MB，设置页整包下载），`Content-Type: application/zip` |

三个路由响应头统一带：

```
Cache-Control: public, max-age=31536000, immutable
```

- 例句音频不提供（`/audio/ex/...` 返回 `20005`），句子朗读端侧 TTS
- `kind` 非 uk/us、`word_id` 含非法字符、文件不存在 → `20005`；路径穿越被路由白名单拒绝（未匹配路径落到统一 404 信封 `40001`）
- `sha256` / `bytes` 以 §4.1 manifest 为唯一依据（ETL 生成时全量计算）

### 4.4 客户端更新与加载流程

```mermaid
sequenceDiagram
    participant App as 客户端
    participant S as 服务端
    App->>S: GET /api/v1/content/version
    S-->>App: {version, audio:{files,bytes}, packs}
    alt version 与本地一致
        Note over App: 零下载
    else 版本变化
        App->>S: GET /api/v1/content/manifest
        S-->>App: db + 14,596 个音频的 sha256 清单
        App->>S: GET /content/db（db.sha256 变化时）
        App->>S: GET /audio/{kind}/{word}.mp3（仅缺失/变化文件）
    end
    App->>S: GET /api/v1/lessons?cefr=a1
    S-->>App: 课程元数据（端侧缓存）
    App->>S: GET /api/v1/lessons/a1-arts-01/sentences
    S-->>App: 本课 10 句（端侧缓存）
    Note over App: 句子朗读：端侧 TTS；单词发音：本地缓存/在线拉取
```

## 5. 学情同步模块（/sync）

M4：端侧离线优先，服务端只存**进度终态快照**（不解析 `fsrs_state`/`read_scores` 内部结构，不做 FSRS 调度与字段合并）。两个接口均需 JWT：请求头带 `Authorization: Bearer <access_token>`（写法见 §1.1，未携带/失效返回 `10004/10005`）。

### 5.1 同步模型

| 概念 | 约定 |
|---|---|
| 条目 | `(item_type, item_id)` 唯一确定，存一份终态快照：`fsrs_state` / `read_scores` / `deleted` / `updated_at` |
| `item_type` | `word`（FSRS 卡片 + 单词跟读统计）或 `sentence`（句子跟读记录） |
| `word` 的 `item_id` | 词条 lemma，同 §3.1 的 `id`（如 `library`；词表稳定） |
| `sentence` 的 `item_id` | 客户端生成的内容指纹（建议 `sha256(归一化 en)[:16]`）；**不要用自增 sentence id**（ETL 重建会重排） |
| `item_id` 格式 | `^[A-Za-z0-9_-]{1,64}$`；服务端不校验条目是否存在于当前内容库 |
| 游标 `rev` | 服务端为**每个用户**独立分配、单调递增（只增不减）；客户端按账号保存 `sync_cursor` |
| 冲突 | 按条目 LWW：比较 `updated_at`（客户端修改时刻，RFC3339 UTC，规范化为秒级）；时间戳相同则**服务端现有优先** |
| 删除 | tombstone：`deleted=true` 的行保留并随拉取下发；MVP 不做 GC |
| 字段语义 | `fsrs_state`/`read_scores` 为 opaque JSON（服务端只校验「是 JSON 对象且序列化 ≤4KB」）；推送缺省某字段 = 保持服务端现值（部分更新外壳） |

### 5.2 POST /sync/progress — 批量推送（JWT）

请求：

| 字段 | 类型 | 必填 | 规则 |
|---|---|---|---|
| `items` | array | ✅ | 1–200 条；整体受 §1 请求体 1MB 上限约束 |
| `items[].item_type` | string | ✅ | `word` / `sentence` |
| `items[].item_id` | string | ✅ | `^[A-Za-z0-9_-]{1,64}$` |
| `items[].updated_at` | string | ✅ | RFC3339（建议 UTC `...Z`；非 UTC 偏移会规范化为 UTC 存储）；**超前服务端时间 >5 分钟拒绝** |
| `items[].fsrs_state` | object | ❌ | 缺省/null = 保持服务端现值；新建时默认 `{}`；JSON 对象且 ≤4KB |
| `items[].read_scores` | object | ❌ | 同上 |
| `items[].deleted` | boolean | ❌ | 缺省 = 保持服务端现值（新建默认 false） |

```json
{
  "items": [
    {
      "item_type": "word",
      "item_id": "library",
      "fsrs_state": { "due": "2026-12-31T08:00:00Z", "stability": 3.2, "state": "Review" },
      "read_scores": { "attempts": 4, "best": 92 },
      "deleted": false,
      "updated_at": "2026-12-30T09:11:02Z"
    }
  ]
}
```

响应 `200`：

```json
{
  "ok": true,
  "data": {
    "results": [
      { "item_type": "word", "item_id": "library", "status": "applied", "rev": 17, "updated_at": "2026-12-30T09:11:02Z" },
      {
        "item_type": "sentence", "item_id": "9f2c1a7be3d04c55", "status": "stale", "rev": 15, "updated_at": "2026-12-30T09:30:00Z",
        "item": { "item_type": "sentence", "item_id": "9f2c1a7be3d04c55", "fsrs_state": {}, "read_scores": { "attempts": 3 }, "deleted": false, "updated_at": "2026-12-30T09:30:00Z", "rev": 15 }
      }
    ],
    "server_time": "2026-12-30T09:40:00Z"
  }
}
```

逐条裁决（批内按出现顺序逐条执行）：

1. 行不存在 → 插入，`applied`，分配新 `rev`。
2. `incoming.updated_at > stored.updated_at` → 覆盖（含 `deleted`），分配新 `rev`，`applied`。
3. `incoming.updated_at == stored.updated_at` 且生效内容一致 → **幂等 no-op**：`applied`，**`rev` 不变**；内容不一致 → `stale`（服务端现有优先）。
4. `incoming.updated_at < stored.updated_at` → 不改库，`stale`，`item` 回传服务端当前行（客户端直接覆盖本地）。

- 推送响应**不返回游标**：`rev` 只随条目给出；游标只由 §5.3 拉取推进（自己的推送会在后续拉取里作为回声出现，客户端按 `(updated_at, rev)` 比较后幂等跳过）。
- `server_time` 供客户端校准时钟（相对偏差 >5 分钟会导致条目被拒）。

错误：

| code | 场景 |
|---|---|
| `30001` | 条目外壳校验失败（类型/键/时间/字段超限/超前时间/deleted 非布尔）；`details` 为 `[{"index":0,"field":"updated_at","message":"..."}]`，一次收集全部错误 |
| `30003` | `items` 为空或超过 200 条 |
| `40000` | 请求体不是合法 JSON / 字段类型错（如 `item_type` 传数字） |

### 5.3 GET /sync/progress?since=<rev>&limit= — 增量拉取（JWT）

| 参数 | 必填 | 说明 |
|---|---|---|
| `since` | ❌ | 游标（上次已消费的最大 `rev`，非负整数），缺省 0 = 全量恢复；非法 → `30002` |
| `limit` | ❌ | 默认 200，范围 1–500；越界/非法 → `30002` |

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

- 返回 `rev > since` 的行，按 `rev ASC`；`next_cursor` = 本页最后一条 rev（无数据时 = `since`）；`has_more=true` 时客户端继续用 `next_cursor` 翻页
- 含 tombstone：`deleted=true` 表示该条目在另一端被删除，客户端应删除本地行（并同样推进游标）
- 游标只在客户端消费完本页后推进；中途失败重拉本页是幂等的（终态快照）

错误：`30002`（`since`/`limit` 非法）。

### 5.4 客户端同步流程

```mermaid
sequenceDiagram
    participant A as 设备 A
    participant S as tilo-server
    participant B as 设备 B（同账号）
    Note over A: 离线学习写本地 + 入待推队列
    A->>S: POST /sync/progress（≤200/批）
    S-->>A: results（applied / stale + item）
    Note over A: stale → 以服务端 item 覆盖本地；applied → 出队
    B->>S: GET /sync/progress?since=cursorB
    S-->>B: items + next_cursor + has_more
    Note over B: 应用（含 deleted）并推进游标，直到 has_more=false
    B->>S: POST /sync/progress（本地新变更）
    A->>S: GET /sync/progress?since=cursorA（拿到 B 的变更）
```

收敛条件：待推队列为空且拉取 `has_more=false`。同步时机由客户端决定（登录后、前台恢复、Wi-Fi、手动），服务端无推送。

## 6. 附录

### 6.1 token 生命周期时序

```mermaid
sequenceDiagram
    participant App as 客户端
    participant S as 服务端
    App->>S: POST /auth/login {username, password}
    S-->>App: access(15min) + refresh(30d)
    App->>S: GET /api/v1/xxx (Bearer access)
    S-->>App: 401 {code:10005}
    App->>S: POST /auth/refresh {refresh_token}
    S-->>App: 新 access + 新 refresh（旧 refresh 作废）
    Note over App: 保存新 token 对，重放原请求
```

### 6.2 变更记录

| 日期 | 变更 |
|---|---|
| 2026-12-29 | M1：信封格式、auth 4 个接口、healthz |
| 2026-12-29 | M2：新增内容模块（words/lookup/sentences），JWT 鉴权生效，错误码 20001–20003 |
| 2026-12-30 | M3：新增内容包版本（content/version、content/manifest）、静态分发（/audio/{kind}/{file}、/content/db、/content/audio-pron.zip）、课程规划（lessons、lessons/{code}/sentences）；例句 audio_ref 置恒空串走端侧 TTS；错误码 20004–20005 |
| 2026-12-30 | M4：新增学情同步模块（§5）：POST/GET /sync/progress（rev 游标 + 按条 LWW + tombstone）；错误码 30001–30003；附录顺延为 §6 |
| 2026-12-30 | 应用版本 0.1.0：`/healthz` 返回 `data.version`；内容自动更新与 ETL 内置服务端（见 docs/CONTENT_UPDATE.md），接口契约不变 |
