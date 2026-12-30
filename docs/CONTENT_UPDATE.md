# 内容自动更新与内置 ETL（docs/CONTENT_UPDATE.md）

版本：v1（2026-12-30，对应 server 0.1.0）

`content.db` 的内容源自第三方开源数据集 [word-atlas](https://github.com/designfuchen/word-atlas)（CC BY 4.0）。
**更新能力属于 tilo-server 项目本身**：部署了服务端即具备检查/拉取/重建/切换的能力，不需要在服务器上单独维护脚本、cron 或 Go 工具链；只需配置「启用 + 时间」。

- 自动更新：内置定时器，按配置每天（或每 N 天）检查上游 `main`，有变化则自动重建并切换
- 手动触发：`tilo-server update-content [--check] [--force]`
- 内置 ETL：`tilo-server etl -source ... -db ... -content-dir ... -with-audio`（等价于构建期 `cmd/etl`）
- 状态与记录：`data/content_state.json`、`data/updates/UPDATE_LOG.md`、`data/updates/<时间>-<旧版本>-<新版本>.md`、`data/backups/<旧版本>/`

## 1. 启用配置（环境变量）

| 变量 | 默认 | 说明 |
|---|---|---|
| `TILO_CONTENT_AUTO_UPDATE` | 关 | `1`/`true` 启用内置定时更新 |
| `TILO_CONTENT_UPDATE_AT` | `04:30` | 每天触发时刻（服务器本地时区 `HH:MM`；需要本地时区请设 `TZ`，如 `TZ=Asia/Shanghai`） |
| `TILO_CONTENT_UPDATE_EVERY_DAYS` | `1` | 最小检查间隔天数：`1` 每天，`2` 隔天（按 `LastCheckDate` 判断） |
| `TILO_CONTENT_REPO` | `designfuchen/word-atlas` | 上游仓库 `owner/repo`（换镜像/分支话用） |
| `TILO_DB_PATH` | `data/tilo.db` | 数据库路径；content/audio/updates/backups/staging 均在其同目录下 |

yecao systemd 单元示例（`/etc/systemd/system/tilo-server.service` 的 `[Service]`）：

```ini
Environment=TZ=Asia/Shanghai
Environment=TILO_CONTENT_AUTO_UPDATE=1
Environment=TILO_CONTENT_UPDATE_AT=04:30
Environment=TILO_CONTENT_UPDATE_EVERY_DAYS=1
```

Docker（`docker-compose.yml`）同样把这些变量放进 `.env` 即可。改完重启服务生效；启动日志会打
`content update: scheduler enabled (every 1 day(s) at 04:30 ...)`。

> 定时器只在到点时触发；服务刚好在到点时刻没运行（重启窗口）则下次到点再检查。手动补跑用下面的命令行子命令。

## 2. 手动命令

```bash
# 只检查上游是否有更新（不下载、不写状态）
tilo-server update-content --check
# → {"changed": true/false, "upstream_commit": "...", "current_version": "...", "state_version": "..."}

# 执行一次完整更新（与定时器同一套流水线；--force 即使 commit 未变也重建）
tilo-server update-content
tilo-server update-content --force

# 内置 ETL（重建内容表 + 打包 content.db/manifest/pron.zip；适合初始化或手工重建）
tilo-server etl -source data/word-atlas.json -db data/tilo.db -content-dir data/content -with-audio
```

注意：手动命令是独立进程，替换 `data/content/` 后**正在运行的服务需要 `systemctl restart tilo-server`** 才能载入新 manifest（自动定时器在进程内更新，会自行 `Reload`，无需重启）。手动执行更新前若服务在跑，建议先停服或确认可短暂中断（内容表替换在一个事务内，秒级）。

## 3. 自动更新流水线（每一步）

```
检查 → 暂存下载 → 全量校验 → staging 构建 → 新旧对比 → 备份 → 应用/切换 → 刷新 manifest → 记录
```

1. **检测**：`GET https://api.github.com/repos/designfuchen/word-atlas/commits/main` 取 commit sha，与状态文件 `data/content_state.json` 的 `upstream_commit` 比较；相同则记为 `up-to-date` 结束
2. **暂存下载**到 `data/staging/<commit>/`：
   - `word-atlas.json`（按该 commit 的 raw 地址固定下载，可复现）
   - `PUBLIC_MANIFEST.json`（上游全量清单）
   - tarball（`codeload.github.com/.../tar.gz/<commit>`）**流式解包**，只取 `public/atlas/audio/{uk,us}/*.mp3`，不落 tar 到磁盘
3. **校验**：
   - `word-atlas.json` 必须可解析且非空（ETL 同样的解析）
   - 音频**全量逐文件**对照上游 `PUBLIC_MANIFEST.json` 的 sha256，且数量完全一致（UK+US 各 7,298，共 14,596；例句 `ex/ex2` 与插画不取）
   - 任一失败 → 中止，不修改线上，记 `error` 到状态文件与 `UPDATE_LOG.md`
4. **staging 构建**：用 `VACUUM INTO` 把运行库快照到 staging（保留 users/progress），在 staging 用内置 ETL 全量重建内容四表并打包 `staging/content/{content.db,manifest.json,audio-pron.zip}`
5. **新旧对比**：词新增/删除、句新增/删除、音频新增/删除/变化（sha256）、课数变化（差异报告素材）
6. **内容完全相同**（重建后 `version` 没变）→ 仅更新 `upstream_commit` 记录，不切换
7. **备份上一次**：`data/backups/<旧 version>/` 保存 `content.db`、`manifest.json`、`audio-pron.zip`、`tilo.db`（应用前主库快照，含用户数据，仅本机）；只保留最近 3 份
8. **应用切换**：
   - 内容四表在一个事务里从 staging 替换进运行库（`ATTACH` + `DELETE`/`INSERT ... SELECT`），`sentences/lessons` 自增序列重置；**users/refresh_tokens/progress 不动**
   - `data/content`、`data/audio` 整目录原子改名替换（旧目录 `.prev` 成功后删除）；音频全量替换 → 上游删掉的音频不会成孤儿
   - 失败时尽量回滚（恢复旧目录 + 用备份的 `tilo.db` 快照回写内容表）
9. **刷新内存 manifest**（进程内 `content.Handler.Reload()`，无需重启）；客户端靠 `content/version` 变化自动走既有差异更新
10. **记录**：`data/updates/UPDATE_LOG.md` 追加一行（时间/commit/版本/规模/音频/结果/报告）；差异报告 `data/updates/<时间>-<旧>-<新>.md` 列出删改明细；`data/content_state.json` 更新

## 4. 上游删词 / 删句怎么处理（按上游方式）

- **直接按上游内容重建，不做软保留/迁移**：ETL 在同一事务里清空 `lemma_index/sentences/words/lessons` 再从新的 `word-atlas.json` 全量写入
- 上游删词 → 该词与其例句从内容库消失；删句同理（句子来自词条例句，同句去重保留首见）
- **用户进度不删除**：`progress` 里的旧 `word`/`sentence` 记录保留为孤儿（服务端不校验条目存在、无外键），接口不报错、只是不再展示；客户端同理
- 同步键跨版本稳定：`word` 用 lemma；`sentence` 用句文内容指纹 `sha256(en)[:16]`（不是自增 id，id 每次重建会重排）
- 课程 `lessons` 按新全集重算，code 可能指向不同句子集（`lesson` 不是同步条目，不影响进度）
- 差异报告会单列「删除词/删除句/删除音频」清单供事后查阅
- `content.db` 只含内容四表（`words/sentences/lemma_index/lessons`）——打包时剥离 `users/refresh_tokens/progress`，用户数据永不进内容包

## 5. 回滚

- 手工回滚（到上一版）：把 `data/backups/<旧 version>/content.db`、`manifest.json`、`audio-pron.zip` 覆盖回 `data/content/`，用备份的 `tilo.db` 覆盖回 `data/tilo.db`（或仅回写内容四表），重启服务；客户端 version 回到旧值会再次差量
- 自动流水线任一校验失败不会动线上数据；应用阶段失败会尝试自动回滚
- 重跑上游旧 commit 不在当前能力内（上游是浮动 `main`）；如需可把 `TILO_CONTENT_REPO` 指向自建镜像/fork 的固定分支

## 6. 目录与文件

```
data/
├── tilo.db                    # 运行库（内容四表 + users/refresh_tokens/progress）
├── content/                   # 内容包：content.db + manifest.json + audio-pron.zip
├── audio/{uk,us}/             # 单词发音（全量替换）
├── content_state.json         # 更新状态：upstream_commit / content_version / last_check / last_update / last_result / last_error
├── updates/
│   ├── UPDATE_LOG.md          # 每次检查/更新的记录表
│   └── <时间>-<旧>-<新>.md    # 差异报告（词/句/音频/课程增删改）
├── backups/<旧 version>/      # 上一次内容备份：content.db、manifest.json、audio-pron.zip、tilo.db
└── staging/<commit>/          # 暂存（成功/失败都会清理）
```

## 7. 测试

- 单元/集成测试：`go test ./...`（`internal/updater` 用 httptest 模拟 GitHub API + tarball + PUBLIC_MANIFEST，覆盖完整更新、旧 content.db 备份、差异报告、UPDATE_LOG、运行库内容表替换、进度孤儿保留、音频全量替换、二次检查 up-to-date、校验失败中止）
- 线上验证：部署后 `curl https://<host>/healthz` 看 `version`；`tilo-server update-content --check` 看上游 commit；下次自动更新后看 `data/updates/UPDATE_LOG.md` 与 `content/version`
