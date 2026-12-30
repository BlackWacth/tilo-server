# M3 设计文档 — 音频资产接入 + 内容包版本化 + 音频分发 + 课程规划

版本：v0.3（设计定稿 + 实现验收）  
日期：2026-12-29（设计） / 2026-12-30（实现验收）  
状态：✅ 实现完成并验收（commit 0d58ae3，验收见 §9）

对应 PRD 里程碑 M3：**内容包版本化 + 音频分发 + 课程规划**（客户端侧的跟读录音/sherpa-onnx 属客户端 M3，不在本文档范围）。
契约在实现验收后落入 `docs/API.md`，错误码见 `docs/ERROR_CODES.md`。

## 0. 前期调研结论（2026-12-29 实测上游仓库）

### 0.1 音频资产盘点与采用决策

word-atlas 仓库 `public/atlas/audio/` 下共 22,905 个 mp3，约 366MB：

| 类型 | 文件数 | 体积 | 内容 | 词表覆盖 | 采用 |
|---|---|---|---|---|---|
| `uk` | 7,298 | 59MB（avg 8KB） | 单词英音 | 100%（7,298/7,298） | ✅ 采用 |
| `us` | 7,298 | 61MB（avg 9KB） | 单词美音 | 100% | ✅ 采用 |
| `ex` | 7,298 | 193MB（avg 27KB） | 例句第一句朗读 | 100% | ❌ 端侧 TTS |
| `ex2` | 1,011 | 53MB（avg 53KB） | 第二句朗读（部分词才有） | 13.9% | ❌ 端侧 TTS |

**决策依据（2026-12-29 用户确认）**：例句音频砍掉，句子朗读全部走端侧 TTS——质量对句子场景够用、语速可调可配合跟读评测，且消除 ex2 仅 13.9% 覆盖的参差；单词发音保留录音——单词是反复听读模仿的核心对象，录音质量差距在此最明显，且 uk/us 双口音是学习功能点。服务端音频负载从 366MB 降至 120MB。

文件命名规整：`audio/{kind}/{word_id}.mp3`，word_id 与词表 `id` 一一对应，无多余文件、无缺失。

### 0.2 授权

- 词库、插画、录音均为 **CC BY 4.0**；署名要求：`Word Atlas contributors — CC BY 4.0` + 授权链接 + 注明是否修改（app「关于」页落地文案）
- 上游 `PUBLIC_MANIFEST.json`（37,725 文件，含 path/bytes/sha256）可直接复用于下载校验与差量对比

### 0.3 获取方式（实现期二选一，raw 逐文件不可行）

1. **优先**：检查上游 GitHub Releases 是否有打包资产
2. **兜底**：repo archive tarball（一次 ~500MB）解压取 `public/atlas/audio/{uk,us}/` 两个子目录

## 1. 目标与范围

| 做 | 不做 |
|---|---|
| 音频资产接入：下载脚本（仅 uk/us）+ 本地音频目录约定 | sherpa-onnx / 跟读评测（客户端 M3） |
| ETL 扩展：audio manifest 生成（仅 uk/us）+ `audio_ref` 置空 + **课程生成** | **例句音频分发（端侧 TTS）**、插画 img/thumb（留后续） |
| 内容包版本化：content.db 只读包 + manifest（sha256 差量依据） | 音频转码/压缩、TTS 合成 |
| 音频分发：按需单文件（immutable 缓存）+ **发音整包 pron.zip**（120MB，可选） | 内容包 P2P/CDN |
| **课程规划：lessons 表生成 + 课程列表/按课加载 API** | 课程人工精调后台（运营工具，后续） |

## 2. 总体架构

```mermaid
flowchart LR
    subgraph build[构建期]
        R[word-atlas repo
        仅取 uk+us 120MB] --> FA[scripts/fetch-audio.sh
        下载 + 上游 manifest 校验]
        FA --> AD[(data/audio/
        uk/ us/)]
        AD + DB[(内容三表)] --> ETL[go run ./internal/etl -with-audio]
        ETL --> CUR[课程生成
        cefr+topic 分组 → 句长升序 → 每课10句]
        CUR --> CDB[data/content/content.db
        只读包：内容三表 + lessons]
        ETL --> MF[data/content/manifest.json
        version + sha256 清单]
        AD --> ZIP[pron.zip 120MB
        设置页整包下载用]
        ZIP --> MF
    end

    subgraph runtime[运行时]
        C[tilo-android]
        C -- 版本检查/差量 --> V[GET /content/version
        GET /content/manifest]
        C -- 数据包全量替换 --> D[GET /content/db]
        C -- 单词发音按需+端侧缓存 --> A[GET /audio/{kind}/{word}.mp3
        immutable]
        C -- 设置页整包下载 --> Z[GET /content/audio-pron.zip]
        C -- 课程列表/按课加载 --> L[GET /lessons
        GET /lessons/{code}/sentences]
    end
```

核心思路：

- **数据包全量替换（小），音频文件级差量（大）**：content.db ~10MB 整包替换；120MB 发音音频按 sha256 逐文件对比，只下变化的
- **例句朗读全部端侧 TTS**：服务端不存不发音例句，`sentences.audio_ref` 恒为空串（M2 契约字段保留以兼容）
- **课程结构服务端规划，句子正文按课拉取**：课程元数据随内容包分发 + API 可查；句子按课加载端侧缓存——服务端将来调整课程内容/顺序无需重发整包

## 3. 课程规划（新增）

### 3.1 数据模型（lessons 表 + sentences 加列）

```mermaid
erDiagram
    lessons ||--o{ sentences : "lesson_id"

    lessons {
        int id PK "自增，游标分页用"
        string code UK "a1-education-01"
        string title "Education · A1 · 01"
        string cefr "a1–c2"
        string topic "education"
        int order_idx "同 cefr 内全局顺序"
        int sentence_count "句数"
    }
    sentences {
        int id PK
        int lesson_id FK "新增，可空（未编课句子）"
        int lesson_order "新增，课内顺序"
        string audio_ref "恒为空串（例句音频转端侧 TTS）"
    }
```

- `sentences` 加两列走 `ALTER TABLE ADD COLUMN`；SQLite 不支持 `ADD COLUMN IF NOT EXISTS`，迁移时先查 `pragma table_info` 判断再执行
- `lesson_id` 允许 NULL：生成规则覆盖不到的句子不强行编课

### 3.2 生成规则（ETL 期，确定性可重跑）

1. 全部句子按 `(cefr, topic)` 分组
2. 组内排序：`len_words ASC, id ASC`（短句先行，由易到难）
3. 每课固定 **10 句**（ETL flag `-lesson-size` 可调，默认 10）
4. 课编码 `{cefr}-{topic}-{nn}`（nn 两位序号）；`order_idx` 同 cefr 内按 topic 字母序连续编号
5. 规模预估：14,598 句 ≈ **1,460 课**；列表接口游标分页承载

### 3.3 API 设计稿（实现验收后落 docs/API.md，均需 JWT）

| 接口 | 说明 |
|---|---|
| `GET /api/v1/lessons` | 课程列表。参数：`cefr`（必填，单值）、`topic`（可选）、`after`（游标=上一页最后一条 order_idx）、`limit`（默认 50 上限 100）。返回 `items[]`（code/title/cefr/topic/order_idx/sentence_count）+ `next_cursor` |
| `GET /api/v1/lessons/{code}/sentences` | 该课句子，按 lesson_order 有序返回；item 结构与 M2 sentences 一致（`audio_ref` 恒为空串，句子朗读走端侧 TTS） |

错误码：20003 参数非法；20005 课程不存在。

### 3.4 端侧加载流程

```mermaid
sequenceDiagram
    participant App as 客户端
    participant S as 服务端
    App->>S: GET /lessons?cefr=a1（课程列表）
    S-->>App: 课程元数据（端侧缓存）
    App->>S: GET /lessons/a1-education-01/sentences
    S-->>App: 本课 10 句（端侧缓存，可离线复习）
    Note over App: 句子朗读：端侧 TTS 实时生成
    Note over App: 学完本课 → 下一课按需拉取
```

- 词卡点词例句仍走 M2 `GET /words/{id}`（examples 在包内 + 接口均有）
- 课程正文按课拉取并本地缓存；已学课程离线可复习

## 4. 内容包与 manifest 设计

### 4.1 data/content/ 目录（运行时挂载卷，gitignore）

```
data/content/
├── content.db      # 只读 SQLite：words/sentences/lemma_index/lessons 四表
├── manifest.json   # 版本与清单
└── audio-pron.zip  # uk+us，~120MB（设置页整包下载）
```

### 4.2 manifest.json 结构

```json
{
  "version": "a1b2c3d4e5f6",
  "generated_at": "2026-12-29T08:00:00Z",
  "db": { "path": "content.db", "sha256": "...", "bytes": 9500000 },
  "audio": { "files": [ { "path": "audio/uk/library.mp3", "kind": "uk", "sha256": "...", "bytes": 8123 } ] },
  "packs": [ { "path": "audio-pron.zip", "sha256": "...", "bytes": 125829120 } ]
}
```

- **version** = `sha256(db.sha256 ‖ sort(audio[].sha256) join)` 前 12 位 hex：任何内容变化必然改变版本号，客户端只靠它判断是否需要更新
- manifest 由 ETL 生成时本地全量计算 sha256（120MB 秒级），上游 PUBLIC_MANIFEST.json 用于下载后抽验
- 服务端启动时加载 manifest 进内存（不进 SQLite——静态资产不膨胀主库，也不参与迁移）

### 4.3 ETL 扩展

1. **sentences.audio_ref 置空**：例句音频转端侧 TTS；列保留（M2 契约兼容），值恒为空串
2. **课程生成**（§3.2）
3. **`-with-audio` 模式**：扫 `data/audio/{uk,us}` → 生成 manifest.json + content.db + pron.zip；无音频目录时仍可跑（只出 db），音频接入不阻塞数据包
4. content.db 打包：从主库 `ATTACH` + 复制内容表 + lessons（`VACUUM INTO` 亦可），不含 users/refresh_tokens/progress——用户数据永不进内容包
5. zip 打包：仅 `pron.zip`（uk+us），记录进 manifest.packs

## 5. API 设计稿汇总（实现验收后落 docs/API.md）

音频与内容包走**公开静态路由**（无 JWT）：资产本身公开（上游即公开下载），immutable 强缓存与鉴权头互斥，带宽滥用风险起步阶段接受，必要时后加限速。课程与数据查询 API（M2 三接口 + lessons）保持 JWT。

| 接口 | 认证 | 说明 |
|---|---|---|
| `GET /api/v1/content/version` | JWT | `{version, generated_at, audio:{files,bytes}, packs[]}`；客户端启动时比对本地版本 |
| `GET /api/v1/content/manifest` | JWT | 完整清单（db + 全部发音文件 + packs 的 sha256），客户端差量计算 |
| `GET /content/db` | 无 | content.db 下载（静态路由，无 /api/v1 前缀） |
| `GET /audio/{kind}/{word}.mp3` | 无 | kind ∈ uk/us；`Cache-Control: public, max-age=31536000, immutable`（内容寻址，永不变更） |
| `GET /content/audio-pron.zip` | 无 | 发音整包（设置页下载） |
| `GET /api/v1/lessons` | JWT | 课程列表（§3.3） |
| `GET /api/v1/lessons/{code}/sentences` | JWT | 按课拉取句子（§3.3） |

错误码 20xxx 追加：

| code | HTTP | 场景 |
|---|---|---|
| 20004 | 503 | content not ready（manifest 未生成，服务端未跑 -with-audio） |
| 20005 | 404 | 资源不存在（kind 非法 / 音频缺失 / 课程不存在） |

## 6. 端侧音频策略（已确认：按需 + 缓存 + 可选整包）

用户确认的端侧策略（2026-12-29）：

1. **单词发音按需在线获取**：点词时拉 `GET /audio/{kind}/{word}.mp3`，端侧 HTTP 缓存（immutable，永久命中）
2. **设置页提供整包下载**：发音包 pron.zip（120MB），Wi-Fi 提示后一次下载，完全离线
3. **例句朗读端侧 TTS**：服务端无例句音频，端侧实时合成（语速可调，可配合跟读评测）
4. **句子按课程规划按需加载**：后端生成课程（§3），端侧每次按课拉取 + 缓存，不一次拉全量列表

服务端接口在「按需 / 整包 / 混合」三种模式下完全一致，后续调整只动客户端策略。

## 7. 模块与文件规划

```
internal/lesson/
└── handler.go       # /lessons 列表 + /lessons/{code}/sentences
internal/content/
├── manifest.go      # manifest 加载（启动时）+ version/manifest 端点
└── static.go        # /audio/、/content/db、/content/audio-pron.zip 静态分发（路径白名单校验，防穿越）
internal/etl/
├── etl.go           # 扩展：-with-audio + audio_ref 置空
├── curriculum.go    # 课程生成（§3.2）
└── pack.go          # content.db 打包（ATTACH 复制）+ manifest 生成（sha256）+ pron.zip 打包
internal/store/
└── store.go         # lessons 表迁移 + sentences 加列（pragma 检查）
scripts/
├── fetch-atlas.sh   # 已有
└── fetch-audio.sh   # 下载 uk/us 音频 + 上游 manifest 校验
```

- Dockerfile **不**打包 data/audio 与 zip（120MB+ 进镜像不可接受），运行时挂载卷：`-v $PWD/data:/app/data`
- 公网链路复用现成 Pangolin 443，音频路径与 API 同域（客户端无需处理跨域）

## 8. 验收标准

1. `fetch-audio.sh` 下载后抽验 100 个文件 sha256 与上游 manifest 一致
2. `go run ./internal/etl -with-audio` 生成 manifest.json + content.db + pron.zip：version 重跑稳定、audio 文件数 = 实际文件数（uk+us 各 7,298）、sentences.audio_ref 恒为空串、lessons 生成且每课 ≤ lesson-size 句
3. `GET /content/version` 返回版本；`GET /audio/uk/library.mp3` 200 且 Content-Type audio/mpeg、immutable 缓存头；穿越路径（`../`）被拒；`GET /audio/ex/library.mp3` 404（ex 已不采用）
4. content.db 可独立打开：四表行数与主库一致，不含任何用户数据
5. `GET /lessons?cefr=a1` 分页连续；`GET /lessons/{code}/sentences` 有序且与该课 sentence_count 一致
6. 客户端模拟流程：version 未变 → 零下载；manifest 对比本地 → 仅下载缺失文件
7. `go vet` / `go build` / 镜像构建通过；API.md、ERROR_CODES.md、PRD 里程碑同步更新

## 9. 验收记录（2026-12-30 实测，commit 0d58ae3）

| 项 | 结果 |
|---|---|
| 1. fetch-audio.sh 抽验 | ✅ `data/audio/{uk,us}` 各 7,298 个 mp3（合计 156MB 磁盘占用 / 126,122,090 字节音频）；对照上游 PUBLIC_MANIFEST.json 随机 100 个文件 sha256 **100/100 一致** |
| 2. ETL `-with-audio` | ✅ content.db=8,945,664 bytes、audio files=14,596、packs=1、version=`2c215e0f4047`；**重跑版本号稳定**（两次均 `2c215e0f4047`）；sentences 14,589 句 `audio_ref` 全空串；lessons 1,508 课（a1×166 / a2×216 / b1×301 / b2×432 / c1×330 / c2×63），每课 ≤10 句、14,589 句全部编课（unassigned=0） |
| 3. 静态音频路由 | ✅ `GET /audio/uk/library.mp3` 200、`Content-Type: audio/mpeg`、`Cache-Control: public, max-age=31536000, immutable`，字节与磁盘一致（8,193）；`us` 正常；HEAD 无 body；Range 206；`/audio/ex/library.mp3` → 404 `20005`；非法 word_id / 穿越路径（含原始 `../` 与 `%2F` 编码）均被拒，无泄漏 |
| 4. content.db 独立性 | ✅ 仅 content 四表（words 7,298 / sentences 14,589 / lemma_index 9,128 / lessons 1,508），无 users/refresh_tokens；manifest `db.sha256` 与磁盘一致；14596 条音频清单文件/大小全对齐 |
| 5. lessons API | ✅ `?cefr=a1&limit=5` 返回 5 条 + 游标；a1 共 166 课分 2 页连续无重叠；`topic` 过滤生效；缺 cefr / 非法 cefr / limit=101 / after=-1 → 400 `20003`；`/lessons/a1-arts-01/sentences` 10 条与 `sentence_count` 一致、`audio_ref` 空；不存在课程 → 404 `20005`；无 token → 401 `10004` |
| 6. 客户端模拟 | ✅ version 未变零下载；manifest 磁盘文件 0 缺失 0 大小不符（差量仅需比对 sha256）；content/version 返回 `{version, generated_at, audio:{files,bytes}, packs}`，manifest 返回完整清单（2.7MB） |
| 7. 构建与回归 | ✅ `go vet ./...` + `go build ./...` + `docker build` 通过；容器挂载 data 卷实测 35 项断言全过（含 M2 回归：words/library、lookup borrowed→borrow、sentences `audio_ref` 空）；API.md §4 / ERROR_CODES.md 20004–20005 / PRD / README 同步 |

实现说明（与设计稿的差异）：
- 静态音频分发落在 `internal/content/static.go`（设计稿 §7 原列 `internal/media`，合并进 content 包，少一个包一层依赖）
- 章节引用：`docs/API.md §4` 为 M3 契约全章（4.1 内容包版本 / 4.2 课程规划 / 4.3 静态资源 / 4.4 客户端流程）
- ETL 用 `docker run --user $(id -u):$(id -g)` 运行，产物属主保持 Hunter:Users（避免 root 文件）
