# Tilo Server 错误码标准（v1）

更新：2026-12-30

## 1. 码段规划

错误码为 **5 位整数**，按模块分段。各模块启动时在本文件登记，客户端对接以本文件为准。

| 码段 | 模块 | 状态 |
|---|---|---|
| 10xxx | auth（注册/登录/token） | ✅ M1 已定义 |
| 20xxx | 内容/词典/句子/课程/内容包 | ✅ M2/M3 已定义（20001–20005） |
| 30xxx | 学情同步 | ✅ M4 已定义（30001–30003） |
| 40000–40099 | 通用客户端错误（跨模块复用） | ✅ |
| 50000+ | 服务器内部错误 | ✅ |

**规则**：

1. 错误码一经发布**不可变更含义、不可复用**，废弃只能标记 deprecated 并新增
2. 每个错误码固定对应一个 HTTP 状态码（映射在下表）
3. 代码中定义在 `internal/errs`，同步登记到本文件

## 2. 通用错误

| code | HTTP | message | 说明 |
|---|---|---|---|
| 40000 | 400 | invalid request | 请求体不是合法 JSON / 超过 1MB / 必填字段缺失 |
| 40001 | 404 | resource not found | 路由不存在或资源不存在 |
| 40002 | 405 | method not allowed | HTTP 方法不匹配 |
| 50000 | 500 | internal server error | 未分类服务端错误（服务端日志有详情，响应不含内部信息） |

## 3. auth 模块（10xxx）

| code | HTTP | message | 触发场景 |
|---|---|---|---|
| 10001 | 409 | username already taken | 注册时用户名已存在（大小写不敏感判重） |
| 10002 | 401 | invalid username or password | 登录失败（统一返回，不区分用户不存在/密码错误） |
| 10003 | 400 | validation failed | 字段校验失败；`details` 为数组：`[{"field":"password","message":"must be 8-16 characters"}]` |
| 10004 | 401 | token invalid | refresh token 不存在或格式非法 |
| 10005 | 401 | token expired | refresh token 超过 30 天有效期 |
| 10006 | 401 | refresh token revoked | refresh token 已被作废（已轮转/已登出/重放） |

客户端对 `10004/10005/10006` 统一处理：跳转登录页，不做区分重试。

## 4. content 模块（20xxx）

| code | HTTP | message | 触发场景 |
|---|---|---|---|
| 20001 | 404 | word not found | /words/{id} 词条不存在 |
| 20002 | 404 | not in dictionary | /lookup 未命中词表与 lemma 索引（正常业务态；客户端按 PRD 用内置虚词词典兜底） |
| 20003 | 400 | invalid query params | /sentences、/lookup、/lessons 参数非法（limit 越界、cefr/topic 值不合法、归一化后 text 为空、len/after 非法） |
| 20004 | 503 | content not ready | /content/version、/content/manifest 取不到 manifest：服务端未跑 `ETL -with-audio` 或 manifest.json 缺失/损坏 |
| 20005 | 404 | resource not found | 资源不存在：音频 kind 非 uk/us、word_id 非法或文件缺失、`/audio/ex/...`（例句音频已弃用）、课程 code 不存在 |

已知数据缺口：词表源 word-atlas 不含部分基础词（go / work / while 等），点词返回 `20002`，属数据源覆盖范围而非缺陷，客户端走内置词典兜底。

## 5. sync 模块（30xxx）

| code | HTTP | message | 触发场景 |
|---|---|---|---|
| 30001 | 400 | invalid sync item | 推送条目外壳校验失败：`item_type` 不在 `word`/`sentence`、`item_id` 不符 `^[A-Za-z0-9_-]{1,64}$`、`updated_at` 缺失/非 RFC3339/超前服务端 >5 分钟、`fsrs_state`/`read_scores` 非 JSON 对象或 >4KB、`deleted` 非布尔。`details` 为 `[{index, field, message}]` |
| 30002 | 400 | invalid cursor | 拉取 `since` 非负整数校验失败，或 `limit` 越界（1–500） |
| 30003 | 400 | batch too large | 推送 `items` 为空或超过 200 条 |

## 6. 变更记录

| 日期 | 变更 |
|---|---|
| 2026-12-29 | M1：建立码段规则，登记通用错误 + auth 10xxx |
| 2026-12-29 | M2：启用内容模块 20xxx（20001–20003） |
| 2026-12-30 | M3：新增 20004（内容包未就绪）、20005（音频/课程资源不存在） |
| 2026-12-30 | M4：启用 30xxx（30001 非法条目、30002 非法游标、30003 批量超限） |
