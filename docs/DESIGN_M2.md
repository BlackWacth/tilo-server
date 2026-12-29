# M2 设计文档 — word-atlas ETL + 词典/句子 API

版本：v0.1（设计稿）  
日期：2026-12-29  
状态：已实现并验证（2026-12-29）——ETL 幂等跑通，覆盖率 93.9%（≥90% 目标达成）；words/lookup/sentences + JWT 鉴权容器实测全过，见 §8 验收记录。

对应 PRD 里程碑 M2：**ETL 跑通 word-atlas 导入 + JWT 鉴权中间件 + lookup/sentences API**。
对接契约在实现完成后落入 `docs/API.md`（本文档 §5 为设计稿，实现时若有出入以 API.md 更新为准）。错误码见 `docs/ERROR_CODES.md` 20xxx 段。

## 1. 目标与范围

| 做 | 不做（留给 M3+） |
|---|---|
| ETL：word-atlas.json → words / sentences / lemma_index 三表 | 内容包版本化与差量下载（M3） |
| JWT 鉴权中间件（M1 只签发，M2 起真正拦截） | 音频文件实际分发（M3，字段先占位） |
| GET /words/{id}、GET /lookup、GET /sentences | 学情同步（M4） |
| 错误码 20xxx 段启用 | 任意文本翻译/补句（非目标） |

## 2. 总体架构

```mermaid
flowchart LR
    subgraph build[构建期 ETL（非服务）]
        A[scripts/fetch-atlas.sh
        下载 word-atlas.json ~8MB] --> B[go run ./internal/etl]
        B --> T1[(words
        7,298 词)]
        B --> T2[(sentences
        ~14,600 句)]
        B --> T3[(lemma_index
        surface → word_id)]
        B --> R[覆盖率报告
        stdout]
    end

    subgraph runtime[运行时]
        C[tilo-android] -- Bearer JWT --> MW[api.JWTMiddleware
        验签 + sub 注入 context]
        MW --> WH[word.Handler]
        MW --> SH[sentence.Handler]
        WH --> LK[/lookup：一次索引查询/]
        WH --> GW[/words/{id}/]
        SH --> QS[/sentences：筛选+游标分页/]
        LK & GW & QS --> DB[(SQLite 同库)]
    end
```

关键决策：**词形还原全部在 ETL 期完成**，运行时 lookup 是一次索引查询，无 NLP 依赖、无延迟。

## 3. ETL 管道设计

### 3.1 数据流

```mermaid
flowchart TB
    J[word-atlas.json
    7,298 词] --> P[解析词条
    w/uk/us/senses/ex/col/fam/tip/cefr/topic]
    P --> W1[words 表
    结构化列 + senses/col/fam 存 JSON 文本]
    P --> S1[例句平铺
    每词 2 句 → sentences
    en 全局唯一去重，cefr 继承来源词]
    S1 --> TKN[分词：小写 + 去标点
    len_words = 词数]
    TKN --> L1[直接命中词表 → 索引]
    TKN --> L2[规则还原 → 命中 → 索引
    复数/动词变位/不规则表 ~100 词]
    TKN --> L3[未命中 → 计入 uncovered
    虚词/专名 → 客户端内置词典兜底]
    L1 & L2 --> T3[(lemma_index)]
    L3 --> R2[覆盖率报告]
```

### 3.2 词形还原（lemma）策略

- **种子**：词表本身的 `w`（含大小写变体）+ `fam` 字段解析出的派生词
- **规则**（按序尝试，命中即停）：
  1. 不规则表：约 100 个高频不规则动词/名词（go→went/gone、man→men…），表随 ETL 内嵌，可增量补充
  2. 复数：`-s / -es / -ies→y / -ves→f`
  3. 动词：`-ed / -ing / -s`，含双写辅音（stopped→stop）与去 e（making→make）
- **验收**：全语料 token 覆盖率 ≥90%（ETL 结束打印：总 token / 直接命中 / 规则命中 / 未覆盖 Top50）
- 未覆盖部分预期为虚词与专名：客户端内置小词典兜底（PRD 既定方案），服务端不为此扩表

### 3.3 执行方式

```bash
scripts/fetch-atlas.sh          # 下载 JSON 到 data/（gitignore，不入库）
go run ./internal/etl \
  -source data/word-atlas.json -db data/tilo.db
```

- 幂等：先清空重建三张内容表再写入；内容数据与用户数据同库不同表，重建不影响 users / refresh_tokens / progress
- sentences 以 `en` 文本 UNIQUE 去重，冲突跳过（同一句偶见于多词例句时保留首见）

## 4. 数据模型（M2 新增三表）

```mermaid
erDiagram
    words ||--o{ sentences : "source_word_id"
    words ||--o{ lemma_index : "word_id"

    words {
        string id PK "词原形，如 library"
        string w "展示形（保留大小写）"
        string uk_ipa "英式音标"
        string us_ipa "美式音标"
        string senses_json "[{pos,zh,en}]"
        string collocations_json "[搭配｜中文]"
        string family_json "[词族]"
        string tip "用法提示"
        string cefr "A1-C2"
        string topic "主题"
    }
    sentences {
        int id PK "自增，稳定输出游标"
        string en UK "例句原文，全局唯一"
        string zh "中文对照"
        string source_word_id FK "来源词"
        string cefr "继承来源词"
        int len_words "词数，供难度筛选"
        string audio_ref "audio/ex/{word}.mp3，M3 启用"
    }
    lemma_index {
        string surface PK "小写形态，如 borrowed"
        string word_id FK "→ words.id"
    }
```

- `lemma_index.surface` 全小写；查询前客户端/服务端先做小写归一
- `sentences.id` 自增即天然游标，`len_words` + `cefr` 建索引支撑筛选
- 新表迁移沿用 `store.Open` 的 `CREATE TABLE IF NOT EXISTS` 列表追加

## 5. API 设计稿（实现后同步进 docs/API.md）

三个接口均需 `Authorization: Bearer <access_token>`（首个需要鉴权的接口，JWT 中间件随此上线）。

### 5.1 GET /words/{id}

- Path：词 id（原形）
- 200：`data` 为完整词条（含 senses / collocations / family / tip / 例句列表）
- 错误：`20001` 词条不存在

### 5.2 GET /lookup?text=borrowed

- `text` 必填：句子中点中的 token 原文（服务端做 trim + 小写归一）
- 200：`data.word` 词条 + `data.exact` 布尔（true=词表精确命中，false=lemma 还原命中）
- 404：`20002` 未收录（客户端收到后走内置虚词词典兜底）
- 实现即 `SELECT word_id FROM lemma_index WHERE surface = ?`，一次查询

### 5.3 GET /sentences

查询参数：

| 参数 | 说明 |
|---|---|
| `cefr` | 可选，多值逗号分隔，如 `a1,a2` |
| `topic` | 可选 |
| `len_min` / `len_max` | 可选，按 `len_words` 过滤 |
| `after` | 可选，游标（上一页最后一条的 id） |
| `limit` | 默认 50，上限 100 |

- 200：`data.items[]` + `data.next_cursor`（null 表示没有更多）
- 排序固定 `id ASC`；游标分页不用 offset，避免数据更新时跳页
- 错误：`20003` 参数非法（limit 越界等）

### 5.4 错误码 20xxx（本阶段启用）

| code | HTTP | message | 场景 |
|---|---|---|---|
| 20001 | 404 | word not found | /words/{id} 未收录 |
| 20002 | 404 | not in dictionary | /lookup 未命中（正常业务态，客户端据此兜底） |
| 20003 | 400 | invalid query params | sentences 筛选参数非法 |

## 6. JWT 中间件设计

```mermaid
sequenceDiagram
    participant App as 客户端
    participant MW as api.JWTMiddleware
    participant H as word/sentence Handler

    App->>MW: GET /api/v1/sentences（Bearer access）
    MW->>MW: 解析并验签 HS256 + 校验 exp
    alt 缺失/格式错/验签失败
        MW-->>App: 401 {code:10004}
    else 已过期
        MW-->>App: 401 {code:10005}
    end
    MW->>H: r.Context() 注入 userID
    H-->>App: 200
```

- 中间件挂在需要鉴权的路由组上（auth 路由不挂），由 `main.go` 路由注册时分组包裹
- claims 仍只 `sub/iat/exp`；`sub` 转成 int64 放 `context`，M4 同步接口直接取用
- access token 过期返回 `10005`（与 refresh 语义区分），客户端按 API.md 既定策略刷新重试

## 7. 模块与文件规划

```
internal/etl/
├── atlas.go        # word-atlas.json 结构体与解析
├── lemma.go        # 还原规则 + 不规则表 + 覆盖率统计
└── etl.go          # 入口：读 JSON → 写三表 → 报告
internal/word/
└── handler.go      # /words/{id} + /lookup
internal/sentence/
└── handler.go      # /sentences
internal/api/
├── jwt.go          # JWTMiddleware（新）
└── respond.go      # 复用
scripts/
└── fetch-atlas.sh  # curl 下载 word-atlas.json
```

新增模块 checklist 沿用 DESIGN_M1 §6：建包 → errs 登记错误码 → ERROR_CODES.md 登记 → API.md 追加章节 → main.go 加路由。

## 8. 验收标准

1. ETL 幂等跑通：`go run ./internal/etl` 两次执行结果一致，覆盖率 ≥90%
2. 无 token 访问 /sentences → 401 `10004`；带有效 token → 200
3. lookup "Borrowed,"（带标点大写）→ 命中 borrow，`exact=false`
4. sentences 游标翻页连续且无重复；cefr+len 筛选生效
5. `go vet` / `go build` / 镜像构建通过；API.md、ERROR_CODES.md、PRD 里程碑同步更新

## 9. 验收记录（2026-12-29 实测）

| 项 | 结果 |
|---|---|
| 1. ETL 幂等 | ✅ 同库重跑成功，仅重建内容三表，用户表不受影响 |
| 覆盖率 | ✅ 93.9%（dict 105,891 + rule 32,516，content tokens 138,828）；未覆盖 Top1 为 while/work/healthcare 等词表外词 |
| 2. JWT 鉴权 | ✅ 无 token 401 `10004`；有效 token 200 |
| 3. lookup 归一化 | ✅ `Borrowed,` → borrow（exact=false）；大小写/标点均归一 |
| 4. sentences 分页 | ✅ 游标翻页连续无重叠（p2 首条 id > p1 末条）；cefr+len_max 筛选生效 |
| 5. 错误路径 | ✅ 20001/20002/20003/10004 全部按信封返回 |
| 构建链 | ✅ go vet + go build + docker build 通过 |

过程发现并修复的缺陷：① ETL 单遍边插边查导致覆盖率虚低（改为预建词典）；② lemma 索引边扫边插触发外键立即检查失败（改为内存收集统一刷库）；③ 运行镜像缺 WORKDIR 导致落在挂载卷外的空库（Dockerfile 加 WORKDIR /app）；④ JSON 列 Scan 进 json.RawMessage 不被 modernc 驱动支持（改 Scan string）；⑤ lookup 未剥标点导致带标点 token 未命中（normalizeInput 归一）。
