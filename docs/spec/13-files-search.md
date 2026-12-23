# 13 附件与检索

## 13.1 附件存储

### 13.1.1 后端

| 后端 | 配置 | 存储路径 |
|---|---|---|
| 本地磁盘（默认） | `files.backend: local`，`files.local.dir` | `<dir>/apps/<key>/<sha256 前 2 位>/<sha256>` |
| S3 兼容（可选） | `files.backend: s3`，`endpoint`、`region`、`bucket`、`prefix`、凭据、`force_path_style` | `<prefix>/apps/<key>/<sha256 前 2 位>/<sha256>` |

- 按内容哈希寻址：同一应用内相同内容只存一份，可能有多条 `files` 行引用同一对象。
- **物理删除**（删除存储中的对象）前，必须确认同一应用中没有其他 `status IN ('uploading','ready','orphan')` 的 `files` 行引用相同的 `sha256`。检查与删除在持有 `pg_advisory_xact_lock(hashtextextended('zeokeel:file:' || <应用 key> || ':' || <sha256>, 0))` 的事务中进行；上传完成（13.1.3 第 4 步）取得同一把锁，避免并发上传的同内容文件被误删。
- 两种后端实现同一个接口 `files.Store`（`Put`、`Open`、`Delete`、`Exists`、`PresignGet`）。
- 迁移：`zeokeel files migrate --from local --to s3` 逐个复制并校验哈希（读取源与写入后各校验一次），成功的对象把 `files.backend` 列改为目标后端，可重复执行（细节见第 15.2 节），完成后切换配置。
- 测试环境（v2，第 6.20 节）的对象键在应用前缀下多一段 `test/`：`<dir>/apps/<key>/test/<sha256 前 2 位>/<sha256>`（S3 同理）。测试环境的 `files` 行只引用该前缀下的对象；同一文件在两个环境中各存一份，互不引用。清空、重置测试环境时删除 `apps/<key>/test/` 前缀；删除应用时随 `apps/<key>/` 一起删除。正式版中任何按前缀列举对象的维护逻辑（孤儿清理、`files migrate`、`doctor --after-restore`）必须跳过 `apps/<key>/test/`。
- 删除应用（第 6.19.2 节第 7 步）：两种后端都实现 `files.AppDeleter`（本地删除 `apps/<key>` 目录；S3 分页列出 `<prefix>/apps/<key>/` 后逐个删除）。
- 多实例部署且使用本地后端时，`files.local.dir` 必须是共享文件系统（NFS 等），`zeokeel doctor` 检查各实例写入的探针文件是否互相可见。

### 13.1.2 元数据

```sql
CREATE TABLE app_<key>_sys.files (
  id            uuid PRIMARY KEY,
  sha256        text NOT NULL,
  size          bigint NOT NULL,
  mime          text NOT NULL,          -- 服务端检测的类型（mimetype 库），不信任客户端声明
  name          text NOT NULL,          -- 原始文件名（清洗后）
  object_id     text NOT NULL,          -- 上传时声明的目标对象稳定 ID
  field_id      text NOT NULL,          -- 上传时声明的目标字段稳定 ID（file / multifile）
  backend       text NOT NULL,          -- local | s3
  status        text NOT NULL,          -- uploading | ready | orphan | deleted
  text_status   text,                   -- none | pending | done | failed | unsupported
  extracted_text text,                  -- 提取的文本（P1，≤ 1 MB）
  uploaded_by   uuid NOT NULL,
  created_at    timestamptz NOT NULL,
  orphan_since  timestamptz
);
CREATE INDEX ix_files_sha256 ON app_<key>_sys.files (sha256);

CREATE TABLE app_<key>_sys.file_link (
  file_id    uuid NOT NULL REFERENCES app_<key>_sys.files(id),
  object_id  text NOT NULL,
  record_id  uuid NOT NULL,
  field_id   text NOT NULL,
  PRIMARY KEY (file_id, object_id, record_id, field_id)
);
CREATE INDEX ix_file_link_record ON app_<key>_sys.file_link (object_id, record_id);
```

`file` 与 `multifile` 字段都不建中间表，记录与文件的关联一律存在 `file_link` 中（写入管道第 12 步维护）。

- `multifile` 字段的文件数上限为字段的 `x-zeokeel-file.maxCount`（默认 20，第 5.5.3 节），写入管道第 10 步校验，超过返回 `validation_failed`；JSON Schema 的 `maxItems` 同样适用（取较小者）。DSL 中不使用 `multiple` 键表示多文件（多文件即 `multifile` 类型），出现时校验失败。
- 记录被**物理删除**时（软删除超过保留期后的清理任务，第 7.8 节），在同一事务中删除该记录的全部 `file_link` 行与 `search_doc` 行；之后不再被任何 `file_link` 引用的文件标记为 `orphan`（`orphan_since = now()`），按 13.1.3 第 6 步的规则清理。软删除不删除 `file_link`（恢复后附件仍在）。

### 13.1.3 上传

1. 调用 `<app>.file.upload`：`{object, field, name, size, mime, sha256?, contentBase64?}`。检查：
   - 调用者对 `object` 有授予 `create` 或 `update` 的条目，且 `field` 是 `file` / `multifile` 字段，并在其中至少一个条目中可写（第 8.11 节）；
   - 大小 ≤ 字段 `maxSize`（缺省 100 MiB，平台上限 `files.max_size`）；
   - MIME 在字段 `accept` 中（缺省为平台白名单：配置文件 `files.mime_allowlist` 给默认值，`platform.setting` 可覆盖，第 15.1.2 节）。
   
   创建 `files` 行（`status = uploading`，`object_id`、`field_id` 为声明的目标），返回 `{fileId, uploadUrl, uploadToken, expiresAt}`。

   **导入文件**（`purpose: "import"`，ADR-054；默认 `purpose` 为 `attachment`）：不传 `field`；检查调用者对 `object` 有授予 `create` 的条目，MIME 只能是 `text/csv` 或 XLSX，大小 ≤ 50 MB（第 7.12 节）。`files` 行的 `object_id`、`field_id` 为空字符串（与导出文件相同），不能被记录字段引用，只有上传者可读、可被其导入任务读取。

   **打印生成的 PDF**（`<obj>.print` 的 `format: pdf`，ADR-087）与导出文件相同：`object_id`、`field_id` 为空字符串，归属调用者，只有调用者可下载；文件名为 `<模板标题>-<日期>-<时间>.pdf`，MIME `application/pdf`，清理规则同导出文件。
2. 客户端 `PUT <uploadUrl>`，请求头 `Authorization: Upload <uploadToken>`，body 为文件内容。
3. 服务端流式写入临时文件，同时计算 SHA-256、检测 MIME；大小、哈希（若声明）、MIME 与声明或白名单不符时拒绝并删除。
4. 写入存储后 `status = ready`。
5. 文件此时尚未关联到记录，**只有上传者可读**。记录的 create / update 中引用 `fileId` 时，写入管道写入 `file_link`；写入前必须满足以下全部条件，否则返回 `validation_failed`（422）：
   - `files.status = 'ready'`；
   - `files.uploaded_by` = 当前用户，或该文件对当前用户已可读（13.1.4）；
   - `files.field_id` = 目标字段（`files.object_id` = 目标对象）。

   条件检查读取 `files` 行时使用 `SELECT … FOR SHARE`，与第 6 步的孤儿标记（`UPDATE files SET status = 'orphan'`）互斥，避免文件在关联的同时被标记为孤儿。
6. 上传后 24 小时仍未关联的文件标记为 `orphan`；关联全部被移除的文件同样标记为 `orphan`（`orphan_since = now()`）。`orphan` 超过 7 天后置为 `deleted`，并按 13.1.1 的规则物理删除。
7. MCP 客户端上传小文件（≤ 5 MiB）可以直接在 `file.upload` 中传 `contentBase64`，一步完成（第 2–4 步在同一请求内执行）。
8. 公开表单（第 11.11 节，ADR-086）：外部人员没有账号，`POST /api/public/forms/<app>/<name>/upload` 以表单的 `runAs` 身份调用第 1 步，返回值另带签名的 `ref`；浏览器照常执行第 2 步。提交时平台把 `ref` 换回文件 ID，并以同一 `runAs` 身份创建记录，因此第 5 步的 "上传者 = 当前用户" 成立。`ref` 只对同一份表单（`formToken`）的同一字段有效。

**`/files/*` 的路由**（`<base>` 为 `files.public_url`，未配置时为 `server.public_url`；`uploadUrl` / `downloadUrl` 都是绝对 URL `<base>/files/<应用 key>/<文件 ID>`）：

| 方法与路径 | 凭据 | 用途 |
|---|---|---|
| `PUT /files/{app}/{id}` | `Authorization: Upload <令牌>` | 上传内容（第 2–4 步） |
| `GET /files/{app}/{id}` | `Authorization: Download <令牌>` | 下载（13.1.4 第 3 步） |
| `POST /files/{app}/{id}` | 表单字段 `token` | 浏览器无法设置请求头时的下载 |
| `GET /files/{app}/{id}/preview?token=…`（P1） | 查询参数中的下载令牌 | 预览（13.1.5） |
| `OPTIONS /files/{app}/{id}` | — | CORS 预检（只在独立文件域名上返回 CORS 头，13.1.5） |

- URL 中的 `{app}` 必须等于令牌所属文件的应用，`{id}` 必须等于令牌中的 `fileId`，否则 401。
- **MIME 一致性（第 3 步）：** 服务端检测结果与声明的 `mime` 不同则拒绝；例外：声明 `text/csv` 而检测为 `text/plain`（单列 CSV 等与纯文本无法区分）时接受，`files.mime` 记为声明的 `text/csv`。

**上传、下载令牌**是无状态的签名令牌，不存库：内容 `{fileId, userId, kind, exp}`（`kind` 为 `upload` / `download`），用平台签名密钥（第 4.4 节）计算 HMAC-SHA256；令牌为 `Base64URL(内容).Base64URL(签名)`。

- 有效期：上传令牌 1 小时，下载令牌 60 秒。有效期内可以重复使用，不要求一次性。
- `/files/*` 收到请求时校验签名、`kind`、`exp`，以及 URL 中的文件 ID 等于 `fileId`；上传还要求 `files.status = 'uploading'` 且 `files.uploaded_by = userId`。任一不符时返回 401。

### 13.1.4 下载

1. 调用 `<app>.file.get`：`{fileId}`。可读条件：
   - 文件未关联任何记录：只有上传者可读；
   - 文件已关联：调用者对**至少一条**引用该文件的记录可读，且该记录上的关联字段对调用者可读（`file_link` + 行级 + 字段级，第 8.8 节读规则第 1、2 条）。
2. 返回 `{name, size, mime, downloadUrl, downloadToken, expiresAt}`（有效期 60 秒，13.1.3）。
3. `GET <downloadUrl>`，请求头 `Authorization: Download <downloadToken>`；浏览器无法设置请求头时，用 `POST`（表单字段 `token`）提交，服务端响应文件。
4. S3 后端：服务端校验后 302 到 S3 预签名 URL（有效期 60 秒）。
5. 每次下载写审计：`/files/*` 不经能力管道，由 files 在下载响应成功后写一条应用审计（`app_<key>_sys.audit`，`capability_id = <app>.file.get`、`channel = http`、`outcome = ok`、`args` 为 `{fileId}`）；`<app>.file.get` 能力本身的调用按第 10.8 节照常记录。

`<app>.file.extract_text`（P1）的权限与 `file.get` 相同，返回 `files.extracted_text`。

### 13.1.5 文件域名与响应头

- 默认在主站同源路径 `/files/*` 上传和下载。**可以（推荐）**配置独立文件域名 `files.public_url`（例如 `https://files.example.com`），使附件内容与主站不同源；配置后 `/files/*` 只在文件域名上提供，`uploadUrl` / `downloadUrl` 指向文件域名。
- **CORS（只在配置了独立文件域名时适用）：** 文件域名对 `PUT` / `POST`（含预检 `OPTIONS`）返回：

```
Access-Control-Allow-Origin: <server.public_url>
Access-Control-Allow-Methods: PUT, POST
Access-Control-Allow-Headers: Authorization, Content-Type
Access-Control-Max-Age: 600
```

  不返回 `Access-Control-Allow-Credentials`（不允许凭据；令牌在 `Authorization` 头或表单字段中）。`Origin` 不等于 `server.public_url` 时不返回 CORS 头。主站 CSP 的 `connect-src`、`form-action` 包含文件域名（第 16.2 节）。
- 下载响应头（两种部署方式相同，一律 `attachment`）：

```
Content-Disposition: attachment; filename*=UTF-8''<编码后的文件名>
Content-Type: <检测的 MIME>
X-Content-Type-Options: nosniff
Content-Security-Policy: sandbox; default-src 'none'
Cross-Origin-Resource-Policy: same-site
Cache-Control: private, no-store
```

- **S3 后端的已知限制：** 下载经 302 跳转到 S3 预签名 URL，响应由 S3 返回，平台无法附加 `X-Content-Type-Options: nosniff`、`Content-Security-Policy: sandbox`、`Cross-Origin-Resource-Policy`；预签名时通过 `response-content-disposition=attachment; filename*=…` 与 `response-content-type=<检测的 MIME>` 指定其中两项。S3 的域名本就与主站不同源，残余风险写入部署文档（ADR-014）。
- 预览（P1）：只有图片（PNG、JPEG、GIF、WebP，不含 SVG）和 PDF 允许 `Content-Disposition: inline`，响应仍带 `X-Content-Type-Options: nosniff` 与 `CSP: sandbox`；其他类型（含 HTML、SVG、XML）一律 `attachment`。预览 URL 把下载令牌放在 query string（有效 60 秒）；P1 确定预览方案时同步调整主站 CSP 的 `img-src`（第 16.2 节）。

### 13.1.6 文本提取（P1）

| 类型 | 实现 |
|---|---|
| PDF | `ledongthuc/pdf` |
| DOCX、XLSX、PPTX | `archive/zip` + `encoding/xml` 读取正文 XML |
| TXT、CSV、MD | 直接读取（检测编码，GBK 转 UTF-8） |
| 其他 | `unsupported` |

- 后台任务 `file.extract_text`（`default` 队列，`unique_key = file.extract_text:<文件 ID>`）执行：上传完成（第 13.1.3 节第 4 步）时在同一事务入队；`<app>.file.extract_text` 读到 `pending` 时补入队（同一文件已排队时去重）。单文件超时 60 秒、提取文本上限 1 MB（超出部分截断）；解压后总大小上限 100 MB、ZIP 条目数上限 10,000（防止压缩炸弹）。
- 结果写入 `files.extracted_text`，供 `file.extract_text` 能力使用；文件已关联且所在对象的该字段在 `search.fields` 中时，为每条关联记录写入 `search_doc`（`source = file:<file_id>`，13.2.2）。

## 13.2 全文检索（P1）

### 13.2.1 分词

- 应用层分词：`go-ego/gse`（`-tags ne` 构建）+ jieba 词典（随平台分发，`dict/` 目录）+ 企业自定义词典 + 业务词（ADR-057）。
- **企业自定义词典：** 平台设置 `search.custom_words`（第 15.1.2 节）：字符串数组，每项 1–32 个字符、不含空白字符，最多 20,000 项（`platform.settings.update` 校验）。控制台 "站点设置" 中的 "企业分词词典" 一行，每行一个词编辑（第 12 章平台管理）。
- **业务词：** 每个正式版应用快照中的应用显示名、对象显示名、字段显示名、枚举选项显示名、流转显示名自动加入（每项去掉首尾空白，2–32 个字符、含汉字、不含空白字符）。
- 两类词中 jieba 词典已有的词不加入（不改变已有词的词频）；加入的词以高词频（100,000）参与分词。
- **生效：** 每个实例各自维护分词器。`settings_changed`（键为 `search.custom_words`，或 listen 重连后的全部重新读取，第 4.3 节）时重新读取企业词典；应用快照加载与发布时更新该应用的业务词，分词器在后台更新（不阻塞事件分发与能力注册；更新期间的再次变化合并为完成后再更新一次）。词集只增加时增量加入；有词被删除时从 jieba 词典重建分词器，重建完成后原子替换（重建期间旧分词器继续服务）。
- **重建索引：** 已有的 `search_doc` 按旧分词建立，新词作为查询词时匹配不到旧文档，因此：修改 `search.custom_words` 时在同一事务中为每个 `active` 应用入队 `app.search_reindex`（`backfill` 队列，`unique_key = app.search_reindex:<应用 key>`，第 15.2 节）；发布使某应用的业务词增加时为该应用入队同一任务（其他应用中含该词的旧文档在其记录下次更新或重建时更新）。`app.search_reindex` 执行前先按当前设置与快照同步本实例的分词器，避免在尚未处理事件的实例上用旧词典重建。
- 索引时：文本 → 分词 → 词列表用空格拼接 → `to_tsvector('simple', …)`。
- 查询时：关键词 → 同样分词 → 词列表用空格拼接 → `plainto_tsquery('simple', $1)`（词之间为 AND），作为绑定参数传入。**禁止**把用户输入拼接进 `to_tsquery`（`&` `|` `!` `:` `(` `)` `'` 等字符会导致语法错误或改变查询语义）。

### 13.2.2 索引表

```sql
CREATE TABLE app_<key>_sys.search_doc (
  object_id   text NOT NULL,
  record_id   uuid NOT NULL,
  source      text NOT NULL,           -- "field:<字段稳定 ID>" 或 "file:<file_id>"
  field_id    text NOT NULL,           -- field: 来源为该字段；file: 来源为附件所在的 file / multifile 字段
  title       text NOT NULL,           -- 记录的 titleField 值
  content     text NOT NULL,           -- 原文（字段值或提取的文本），≤ 1 MB
  tokens      tsvector NOT NULL,       -- to_tsvector('simple', <content 分词后空格拼接>)
  owner_id    uuid,                    -- 冗余，用于快速预过滤
  row_version bigint NOT NULL,         -- 建索引时记录的 row_version
  updated_at  timestamptz NOT NULL,
  PRIMARY KEY (object_id, record_id, source)
);
CREATE INDEX ix_search_doc_tokens ON app_<key>_sys.search_doc USING gin (tokens);
```

- **未声明 `search` 的对象（ADR-103）：** 以标题字段（`titleField`，文本、长文本、自动编号、邮箱、电话类型）与全部自动编号字段兜底参与检索（敏感与加密字段除外），使用户能按名称、编号找到记录；显式声明 `search: {fields: []}` 表示不参与检索。下文的 "`search.fields`" 均指这一有效字段集。
- **索引缺口补建（ADR-103）：** 系统任务 `search_index_gaps`（每 15 分钟）检查每个 `active` 应用：有检索字段、已有记录、却没有任何 `search_doc` 行的对象（升级后兜底的对象、旧版本未建索引的数据）存在时入队 `app.search_reindex`（同一 `unique_key`，已排队时不重复）。
- 按字段分行：`search.fields` 中的每个文本字段一行（`source = field:<字段 ID>`）；附件字段在 `search.fields` 中时，每个已关联且已提取文本的文件一行（`source = file:<file_id>`）。值为空的字段不建行。
- 记录 create / update / 流转 / delete / restore 产生的事件由 `search.index` 订阅者在任务中异步处理（第 11.3 节，延迟通常 < 2 秒）：重新读取记录当前值，在一个事务中删除该记录的全部 `search_doc` 行再重建；记录已软删除时只删除。事件不保证顺序，因此处理器不使用事件中的记录内容。`file_link` 变化与文本提取完成时同样重建该记录的 `file:` 行。
- 修改 `search.fields` 后由回填任务重建该对象的索引。
- **PG 19 升级注意：** 满足第 2.1.1 节条件（数据库 locale provider 为 ICU 或 builtin，且用 pg_upgrade 从旧版本升级）时，必须由回填任务重建全部 `search_doc`（重新执行 `to_tsvector('simple', …)`）；`tokens` 是存储的 tsvector，单独执行 `REINDEX` 不够。libc provider 的数据库不受影响。

### 13.2.3 检索能力

`<app>.search`：`{query, objects?: string[], limit?: ≤50}`。

1. **确定可检索的字段：** 对每个候选对象，取当前用户**在所有授予 `read` 的条目中均未被 deny** 的字段（第 8.8 节读规则第 4 条）与 `search.fields` 的交集；`file:` 来源要求其附件字段在该集合中。用户对某对象没有任何授予 `read` 的条目时，该对象不参与检索。
2. **候选：** 只在上一步允许的 `(object_id, field_id)` 范围内匹配，按 `ts_rank` 取前 `limit × 5` 条记录：

```sql
SELECT object_id, record_id, max(ts_rank(tokens, q)) AS score
  FROM app_<key>_sys.search_doc, plainto_tsquery('simple', $1) AS q
 WHERE tokens @@ q
   AND object_id || '/' || field_id = ANY($2::text[])   -- 允许的 "对象 ID/字段 ID"
 GROUP BY object_id, record_id
 ORDER BY score DESC
 LIMIT $3;
```

3. **可见性：** 按对象分组，对每组候选 ID 调用该对象的查询编译器（`id IN (…)` + 行级谓词，含共享），过滤掉不可见的记录。`file:` 来源另外要求该文件仍关联在该可见记录上（`file_link` 存在）。
4. **结果：** `[{object, id, title, snippet, score}]`，截取前 `limit` 条。`title` 取第 3 步查询编译器投影的 `titleField`（该字段对当前用户不可读时为空），**不使用** `search_doc.title`。`snippet` 由应用层从**匹配行**的 `content` 生成：按查询分词结果定位第一个命中的词，截取前后各 60 个字符，命中词用全角方括号 `【` `】` 包围（纯文本，不输出 HTML 标记，前端按纯文本渲染后再替换为高亮样式）；不使用 `ts_headline`（`simple` 配置无法定位中文词）。

**为什么要过滤：** `search_doc` 本身不带权限；字段级过滤（第 1、2 步）防止借检索命中探测被 deny 的字段或不可读附件的内容，行级过滤（第 3 步）必须用查询编译器确认可见性。`snippet` 只来自参与匹配的可读字段。

### 13.2.4 全局搜索（ADR-094）

`platform.search`：`{query, apps?: string[], limit?: ≤ 50（默认 20）}`，已登录用户。

1. **应用范围：** 经注入的 `search.AppDirectory`（第 3.3 节）取调用者在正式版中有任一有效角色、`active`、已上线、且当前快照中有参与检索的对象（含 ADR-103 的标题与编号兜底）的应用；`apps` 只能缩小这个范围。经 MCP / API 令牌调用时（`Channel` 为 `mcp` / `api`），再去掉令牌 scope 不覆盖 `app:<key>:read` 的应用：能力本身只需要 `platform:read`，不能借它读到令牌没有授权的应用数据（第 8.2 节，ADR-523）。测试版不参与。
2. **逐应用检索：** 对每个应用调用 `<app>.search` 的同一实现（第 13.2.3 节，字段裁剪、行级过滤与读审计规则不变），每个应用取前 `limit` 条。并发上限 8，单应用超时 1.5 秒，总超时 3 秒；超时或出错的应用列入 `skipped: [{app, reason: timeout | error}]`，结果带 `partial: true`。关键词本身无效（空、超长）时返回 `invalid_input`。
3. **合并：** 各应用的分数都是同一种 `ts_rank`，直接按分数降序合并（同分按应用 key、记录 ID），截取前 `limit` 条。项为 `{app, appTitle, object, objectTitle, id, title, snippet, score}`，`appTitle` 取应用名称（`platform.app.name`，ADR-103），`objectTitle` 取快照中对象的 `metadata.title`。
4. **限制：** `RateClass = heavy`。不建跨应用索引，因此权限语义与应用内检索完全一致；应用很多时延迟受总超时约束（需要更快时再考虑平台级倒排索引）。

前端：控制台顶栏搜索输入 ≥ 2 个字（防抖 300 毫秒）时调用 `platform.search`，按应用分组显示记录结果，应用名（按名称、品牌标题、key 与描述匹配，显示应用名称）与模板的匹配结果保留，顺序为应用（最多 5 个）、记录、模板（最多 3 个）；下拉默认高亮第一项，回车打开它（记录还在搜索、没有可打开的项时等结果返回后打开，ADR-103）；记录分组名为应用名称（`appTitle`）；`partial` 时提示 "部分应用未返回结果"（第 12.11.1 节）。

## 13.3 语义检索（P2）

- 依赖 `pgvector` 1.0.0（可选扩展）；未安装时功能关闭。
- 向量由企业配置的嵌入模型接口生成（OpenAI 兼容接口）；平台不内置模型。对嵌入接口的出站请求遵守第 16.6 节。
- 向量按 `search_doc` 的行（字段 / 文件）生成，与全文检索合并排序（RRF），同样经过 13.2.3 第 1–3 步的字段与行权限过滤。

实现：`internal/search/semantic`（M5）。

- **安装与检测：** 平台不执行 `CREATE EXTENSION`。初始化撤销了 `public` 的 USAGE（第 4.1 节），因此由 DBA 在平台库中把扩展装在专用 schema 并授予 USAGE：`CREATE SCHEMA extensions; GRANT USAGE ON SCHEMA extensions TO PUBLIC; CREATE EXTENSION vector WITH SCHEMA extensions;`。`semantic.Detect` 读取 `pg_extension`；扩展不存在或当前角色对其 schema 无 USAGE 时视为不可用。类型与运算符一律按扩展所在 schema 限定（`<schema>.vector`、`OPERATOR(<schema>.<=>)`）。
- **向量表**（DDL 由 `semantic.TableDDL` 生成，`semantic.CreateTable` 以应用 owner 执行，可重复执行；维度变化时报错，须删除后回填）：

```sql
CREATE TABLE app_<key>_sys.search_vec (
  object_id    text NOT NULL,
  record_id    uuid NOT NULL,
  source       text NOT NULL,             -- 与 search_doc 同一主键
  model        text NOT NULL,             -- 生成向量的模型；更换模型后旧向量视为过期
  content_hash text NOT NULL,             -- search_doc.content 的 SHA-256
  embedding    <schema>.vector(<维度>) NOT NULL,   -- 维度 1–2000（HNSW 上限）
  updated_at   timestamptz NOT NULL,
  PRIMARY KEY (object_id, record_id, source)
);
CREATE INDEX ix_search_vec_embedding ON app_<key>_sys.search_vec USING hnsw (embedding <schema>.vector_cosine_ops);
GRANT SELECT, INSERT, UPDATE, DELETE ON app_<key>_sys.search_vec TO zeokeel_app_<key>_rw;
```

  不设外键：`search_doc` 重建（先删后插）时，内容未变的行按 `content_hash` 复用向量，不重复调用嵌入接口。
- **建表时机：** `semantic.EnsureTable(迁移器池, key, 维度)`：在 `app.provision` 建系统表之后与 `zeokeel upgrade` 中按配置调用；未配置嵌入接口（维度为 0）或扩展不可用时为空操作。
- **生成：** `search.index` 任务在 `Reindex` 之后调用 `Sync(记录)`：删除对应 `search_doc` 行已不存在的向量；对缺少向量或 `model` / `content_hash` 不符的行，在事务外调用嵌入接口，再写入（只在 `search_doc` 内容仍与生成时一致时写入）。开启语义检索或更换模型后由回填任务 `Backfill` 分批处理全应用。
- **嵌入接口：** `POST <base_url>/embeddings`，`{"model", "input": [...], "encoding_format": "float"}`（可选 `dimensions`），`Authorization: Bearer <api_key>`（配置了时）；经 `internal/outbound`；每请求最多 64 条，每条截断到 2000 个字符；响应按 `index` 对应输入，维度必须等于配置值。
- **检索（`<app>.search` 的处理器，输入输出不变）：** 第 1 步同 13.2.3；全文候选（`ts_rank`）与向量候选（余弦距离，每条记录取最近的行，`SET LOCAL hnsw.iterative_scan = relaxed_order`）各取 `limit × 5`，两者都只在允许的 `(对象, 字段)` 范围内且 `file:` 来源须仍关联；用 RRF（`k = 60`，得分 Σ 1/(k + 名次)）合并，再经第 3 步行级过滤；`score` 为 RRF 得分。摘要：全文命中的记录按第 4 步；只由向量命中的记录取允许字段中距离最近的行的 `content`，按 `Snippet` 规则（无命中词时取开头 120 个字符）。
- **关闭与降级：** 扩展不可用、向量表未建或未配置嵌入接口时，`<app>.search` 与 `Sync` / `Backfill` 等同于全文检索 / 空操作；检索时嵌入接口出错则记录警告并退回全文检索，不报错。
