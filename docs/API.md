# Tilo Server API 对接文档（v1）

版本：v1（覆盖 M1–M3）  
更新：2026-12-30

本文档是客户端对接的唯一依据。每个模块启动时在此追加对应章节，格式不变。

## 1. 基础约定

| 项 | 值 |
|---|---|
| Base URL | `http(s)://<host>:<port>/api/v1` |
| 传输格式 | JSON（`Content-Type: application/json; charset=utf-8`） |
| 请求体上限 | 1 MB，超限返回 `40000` |
| 时间格式 | UTC 秒级 RFC3339，如 `2026-12-29T08:00:00Z` |
| 编码 | UTF-8 |

### 1.1 统一响应信封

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

### 1.2 认证方式

需要认证的接口（M2 起出现）在请求头携带 access token：

```
Authorization: Bearer <access_token>
```

- access token 有效期 **15 分钟**（`tokens.expires_in` 返回确切秒数）
- refresh token 有效期 **30 天**，一次一用（rotation）：每次刷新旧 token 立即作废并签发全新一对
- 客户端建议：收到 `10004/10005/10006` 时用 refresh token 调 `/auth/refresh`；刷新失败则跳转登录页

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

### 2.6 GET /healthz — 健康检查（Base URL 之外，无 /api/v1 前缀）

响应 `200`：`{"ok":true,"data":{"status":"ok"}}`

## 3. 内容模块（/words /lookup /sentences）

三个接口均需认证（Bearer access token，见 §1.2，未携带/失效返回 `10004/10005`）。查询词服务端统一归一：小写 + 剥首尾标点与符号（点词原文 `Borrowed,` 等价于 `borrowed`）。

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

## 5. 附录

### 5.1 token 生命周期时序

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

### 5.2 变更记录

| 日期 | 变更 |
|---|---|
| 2026-12-29 | M1：信封格式、auth 4 个接口、healthz |
| 2026-12-29 | M2：新增内容模块（words/lookup/sentences），JWT 鉴权生效，错误码 20001–20003 |
| 2026-12-30 | M3：新增内容包版本（content/version、content/manifest）、静态分发（/audio/{kind}/{file}、/content/db、/content/audio-pron.zip）、课程规划（lessons、lessons/{code}/sentences）；例句 audio_ref 置恒空串走端侧 TTS；错误码 20004–20005 |
