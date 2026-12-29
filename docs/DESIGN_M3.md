# M3 设计文档 — 音频资产接入 + 内容包版本化 + 音频分发

版本：v0.1（设计稿）  
日期：2026-12-29  
状态：设计完成，实现未开始

对应 PRD 里程碑 M3：**内容包版本化 + 音频分发**（客户端侧的跟读录音/sherpa-onnx 属客户端 M3，不在本文档范围）。
契约在实现验收后落入 `docs/API.md` §4，错误码见 `docs/ERROR_CODES.md`。

## 0. 前期调研结论（2026-12-29 实测上游仓库）

### 0.1 音频资产盘点

word-atlas 仓库 `public/atlas/audio/` 下共 **22,905 个 mp3，约 366MB**：

| 类型 | 文件数 | 体积 | 内容 | 词表覆盖 |
|---|---|---|---|---|
| `uk` | 7,298 | 59MB（avg 8KB） | 单词英音 | 100%（7,298/7,298） |
| `us` | 7,298 | 61MB（avg 9KB） | 单词美音 | 100% |
| `ex` | 7,298 | 193MB（avg 27KB） | 例句第一句朗读 | 100% |
| `ex2` | 1,011 | 53MB（avg 53KB） | 第二句朗读（部分词才有） | 13.9% |

文件命名规整：`audio/{kind}/{word_id}.mp3`，word_id 与词表 `id` 一一对应，无多余文件、无缺失。

### 0.2 授权

- 词库、插画、录音均为 **CC BY 4.0**；署名要求：`Word Atlas contributors — CC BY 4.0` + 授权链接 + 注明是否修改（app「关于」页，M2 已在 PRD 登记，实现时落地文案）
- 上游 `PUBLIC_MANIFEST.json`（37,725 文件，含 path/bytes/sha256）可直接复用于下载校验与差量对比

### 0.3 获取方式（实现期二选一，raw 逐文件不可行）

1. **优先**：检查上游 GitHub Releases 是否有打包资产
2. **兜底**：repo archive tarball（一次 ~500MB）解压取 `public/atlas/audio/` 四个子目录

## 1. 目标与范围

| 做 | 不做 |
|---|---|
| 音频资产接入：下载脚本 + 本地音频目录约定 | sherpa-onnx / 跟读评测（客户端 M3） |
| ETL 扩展：audio manifest 生成 + `audio_ref` 修正（ex/ex2） | 插画 img/thumb 分发（词卡插图，留后续） |
| 内容包版本化：content.db 只读包 + manifest（sha256 差量依据） | 音频转码/压缩、TTS 合成 |
| 音频分发：静态路由 + immutable 强缓存 | 内容包 P2P/CDN |

## 2. 总体架构

```mermaid
flowchart LR
    subgraph build[构建期]
        R[word-atlas repo
        public/atlas/audio/ 366MB] --> FA[scripts/fetch-audio.sh
        下载 + 上游 manifest 校验]
        FA --> AD[(data/audio/
        uk/ us/ ex/ ex2/)]
        AD + DB[(内容三表)] --> ETL[go run ./internal/etl -with-audio]
        ETL --> MF[data/content/manifest.json
        version + sha256 清单]
        ETL --> CDB[data/content/content.db
        只读包（仅内容三表）]
    end

    subgraph runtime[运行时]
        C[tilo-android] -- 1.查版本 --> V[GET /content/version]
        C -- 2.差量对比 --> M[GET /content/manifest]
        C -- 3.拉数据包 --> D[GET /content/db]
        C -- 4.按需/批量拉音频 --> A[GET /audio/{kind}/{word}.mp3
        Cache-Control: immutable]
    end
```

核心思路：**数据包全量替换（小），音频文件级差量（大）**。content.db ~10MB 整包替换不值得做增量；366MB 音频按 sha256 逐文件对比，只下变化的。

## 3. 内容包与 manifest 设计

### 3.1 data/content/ 目录（运行时挂载卷，gitignore）

```
data/content/
├── content.db      # 只读 SQLite，仅 words/sentences/lemma_index 三表（从 tilo.db 抽取打包）
└── manifest.json   # 版本与清单
```

### 3.2 manifest.json 结构

```json
{
  "version": "a1b2c3d4e5f6",
  "generated_at": "2026-12-29T08:00:00Z",
  "db":     { "path": "content.db", "sha256": "...", "bytes": 9500000 },
  "audio":  { "files": [ { "path": "audio/uk/library.mp3", "kind": "uk", "sha256": "...", "bytes": 8123 } ] }
}
```

- **version** = `sha256(db.sha256 ‖ sort(audio[].sha256) join)` 前 12 位 hex：任何内容变化必然改变版本号，客户端只靠它判断是否需要更新
- manifest 由 ETL 生成时本地全量计算 sha256（366MB 秒级），上游 PUBLIC_MANIFEST.json 用于下载后抽验
- 服务端启动时加载 manifest 进内存（不进 SQLite——静态资产不膨胀主库，也不参与迁移）

### 3.3 ETL 扩展

1. **audio_ref 修正**（M2 遗留）：例句循环按下标分配——`Ex[0]` → `audio/ex/{id}.mp3`；`Ex[1]` → 有 `ex2` 时 `audio/ex2/{id}.mp3`，否则空串。当前两句都误指向 ex
2. **`-with-audio` 模式**：扫 `data/audio/` 四个子目录 → 生成 manifest.json + content.db；无音频目录时可跑（只出 db），音频接入不阻塞数据包
3. content.db 打包即从主库 `ATTACH` + 复制内容三表（VACUUM INTO 亦可），不含 users/refresh_tokens/progress——用户数据永不进内容包

## 4. API 设计稿（实现验收后落 docs/API.md §4）

音频与内容包走**公开静态路由**（无 JWT）：资产本身公开（上游即公开下载），客户端下载用原生 HTTP 栈，且 immutable 缓存与鉴权头互斥。数据查询 API（M2 三接口）保持 JWT。带宽滥用风险起步阶段接受，必要时后加限速。

| 接口 | 说明 |
|---|---|
| `GET /api/v1/content/version` | `{version, generated_at, audio:{files,bytes}, db:{sha256,bytes}}`；客户端启动时比对本地版本 |
| `GET /api/v1/content/manifest` | 完整清单（db + 全部音频文件 sha256），客户端差量计算 |
| `GET /content/db` | content.db 下载（无 /api/v1 前缀，静态路由） |
| `GET /audio/{kind}/{word}.mp3` | kind ∈ uk/us/ex/ex2；`Cache-Control: public, max-age=31536000, immutable`（内容寻址，永不变更） |

错误码沿用 20xxx 段追加：

| code | HTTP | 场景 |
|---|---|---|
| 20004 | 503 | content not ready（manifest 未生成，服务端未跑 -with-audio） |
| 20005 | 404 | 资源不存在（kind 非法 / 音频文件缺失 / 版本不存在） |

## 5. 分发模式选型（待确认，见 §7）

| 模式 | 说明 | 优点 | 代价 |
|---|---|---|---|
| A 按需单文件 | 点词时拉单条音频 + 本地缓存 | 零等待上手，流量最小 | 离线体验依赖缓存命中 |
| B 分层整包 | `pron.zip`(uk+us 120MB) + `examples.zip`(ex+ex2 246MB) Wi-Fi 一次下载 | 完全离线，一次到位 | 首装大；例句包 246MB 偏重 |
| **C 混合（推荐）** | 数据包必下（~10MB）；音频默认按需（A），设置页提供「预下载发音包/例句包」开关（B） | 兼顾两者，客户端实现增量小 | 服务端无差别，工作量在客户端 |

服务端三种模式下的接口完全一致（manifest + 静态文件），选型只影响客户端策略——这正是把决策后置到客户端的原因。

## 6. 模块与文件规划

```
internal/content/
├── manifest.go     # manifest 加载（启动时）+ version 端点 + manifest 端点
└── static.go       # /audio/ 与 /content/db 静态分发（路径白名单校验，防穿越）
internal/etl/
├── etl.go          # 扩展：audio_ref 修正 + -with-audio
└── pack.go         # content.db 打包（ATTACH 复制三表）+ manifest 生成（sha256）
scripts/
├── fetch-atlas.sh  # 已有
└── fetch-audio.sh  # 下载音频 + 上游 manifest 校验
```

- Dockerfile **不**打包 data/audio（366MB 进镜像不可接受），运行时挂载卷：`-v $PWD/data:/app/data`
- 公网链路复用现成 Pangolin 443，音频路径与 API 同域（客户端无需处理跨域）

## 7. 待用户确认的决策点

| # | 决策 | 推荐 | 影响面 |
|---|---|---|---|
| 1 | 分发模式 A/B/C | **C 混合** | 客户端下载策略；服务端无差别 |
| 2 | ex2 第二句音频（246MB 例句包的一部分）是否纳入首版 | **纳入**（ex2 只 53MB，manifest 全量登记，客户端可选拉取） | manifest 完整性 |
| 3 | 音频静态路由是否需要 JWT | **不需要**（见 §4 理由） | 客户端下载栈复杂度 |

## 8. 验收标准

1. `fetch-audio.sh` 下载后抽验 100 个文件 sha256 与上游 manifest 一致
2. `go run ./internal/etl -with-audio` 生成 manifest.json + content.db：manifest version 稳定（重跑不变）、audio 文件数 = 实际文件数、sentences.audio_ref 第二句正确指向 ex2/空
3. `GET /content/version` 返回版本；`GET /audio/uk/library.mp3` 200 且 Content-Type audio/mpeg、带 immutable 缓存头；穿越路径（`../`）被拒
4. content.db 可独立打开：只含内容三表，行数与主库一致；不含任何用户数据
5. 客户端模拟流程：version 未变 → 零下载；manifest 对比本地 → 仅下载缺失文件
6. `go vet` / `go build` / 镜像构建通过；API.md、ERROR_CODES.md、PRD 里程碑同步更新
