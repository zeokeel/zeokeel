status: done

# PARITY — packages/experimental/cot-translation-bundle

DSH: `packages/experimental/cot-translation-bundle`
（`@deepseek-ai/dsh-experimental-cot-translation-bundle` v0.2.3-alpha.3）。
**可选 bundle**：`src/index.ts` 只有 `export {}`（运行期实体全在 `cordis.patch.yml`），
`package.json` 的 `dsh.bundle.patch` 指向该文件，`dependencies` 是两个被插入的包。
本包**不注册 Loader 行**。

功能：把“推理（CoT）机器翻译”整层挂进 profile —— `translator` 服务（Bing 默认匿名端点 /
付费原生 Flash 路线）+ `cot-translation` 前台（偏好 `provider: bing`、`targetLanguage: auto`）。

## 文件对照

| DSH 文件 | Go 文件 |
| --- | --- |
| `cordis.patch.yml` | `rows.go`（`Rows`：两条 insert 行的 id/name/config，保持声明顺序） |
| `src/index.ts`（`export {}`） | `package.go`（`PackageName` + 不注册行；包注释说明运行期实体在 patch 里） |
| `package.json`（`name`、`dsh.bundle.patch`、`dependencies`） | `package.go`（`PackageName`）+ `rows.go`（依赖关系即行的顺序：服务行在前、消费者在后） |

运行时装配：`app-boot` 的 `BundlePatchFiles`/`ReadBundlePatches` 从**已发布包目录**（`embedded:` 或磁盘）
读取该 `cordis.patch.yml` 并作为 profile 层应用（与 `packages/bundle/base` 同一做法）；`rows.go`
是同一 patch 的 Go 数据镜像，用于测试、审计与“缺实现的行使组合失败可见”（HANDOFF D2）。
配置只有 `cot-translation` 行有：`provider: bing`、`targetLanguage: auto`（插件页偏好，volatile，改配置立即生效）。

## 测试

`rows_test.go`：

1. `TestRowsMatchThePublishedPatch`——读
   `frontend/node_modules/@deepseek-ai/dsh-experimental-cot-translation-bundle/cordis.patch.yml`
   （回退 `frontend/dist/bundles/@deepseek-ai/...`），按 YAML 结构逐行校验 `insert` 的 id/name/config
   与 `Rows` 完全一致；未安装发布包时 `t.Skipf`（本机已用发布产物实测通过）。
2. `TestRowsHaveUniqueIDsNamesAndDeclaredOrder`——行 id/name 非空且唯一、顺序为“服务在前”、
   `cot-translation` 的 config 就是 patch 写的那两个键、两行都能通过编译期注册表 `registry.Lookup` 解析。
3. `TestBundleRowsParseAndActivateUnderTheRealLoader`——**真实 Loader 组合**：把 profile 形状的行
   （webserver、credentials、connection、authentication-token、typert registry、api-gateway、session、
   projection、agent、llm、system-prompt、tools、native registry、agent-loop、commands、fs-local、
   remote-access、default-model、JSONL 持久、session-query、file-upload、workspace、session-controller）
   与 `Rows` 一起写成 `cordis.yml`，经 `appboot.MountRootInclude` 解析后，断言每个条目不 unresolved 且
   Active，两条 patch 行保持发布的 id/name、`cot-translation` 的生效 config 与 `Rows[1].Config` 同成员
   同取值（条目 config 从 `cordis.yml` 读出来是 `*sf.Object`，有序；比较前两侧过 `plainConfig` 归一成
   普通对象——键集合与取值仍严格比较，键序保持本身由 include/loader 的有序配置用例钉住），
   并且 `translator` 与 `cotTranslation` 两个服务都被提供。
4. `TestRemoteLimitsReadsTheComposedPreferences` / `TestRemoteTranslateUsesTheComposedTranslator`——
   在同一个组合上启动真实 webserver 并登录（`internal/gatewaytest` 的 `Host`/`Call`），走真实 HTTP
   `POST /api/cotTranslation/limits`（结果逐字节比对）与 `/api/cotTranslation/translate`：
   匿名 Bing 回环端点收到 `to=zh-Hans`、无 `from`、体为 `["…"]`，返回译文原样上线；
   未被配置选中的 provider 折叠成 `cotTranslation/failed` 且不派发。全程不触外网。

## 偏差

- **组合测试补充了部署行**：bundle 本身只插入 2 行，但它们叠在 base/web-app 等 profile 层之上才有
  意义，因此组合测试按真实 profile 的形状补上依赖行（与 DSH 的 `tests` 组合一个已装 profile 等价），
  另加两个测试 seam（不落图的 attachment store、只读 Session 查询引擎）——它们不是被测行为。
  用户可见后果：无。
- **测试里覆盖了 `translator` 行的两个端点**：发布的 patch 不给该行配置，因而它指向真实
  Bing/Google 端点；为了不触外网，组合测试把 `bingEndpoint`/`googleEndpoint` 指向 `httptest` 回环服务器
  （`Rows` 本身与发布 patch 完全一致，这一覆盖只写在测试的 YAML 里）。
  用户可见后果：无（部署时用的仍是 patch 原值）。
- **`dsh.bundle.patch` 的读取时机**：DSH 的 composer 读 YAML；Go 亦读 YAML（`app-boot`），
  `rows.go` 只是同内容的 Go 镜像而不是第二个事实来源——两者靠上面第 1 条测试强制一致。
  用户可见后果：无。

## 未移植

（无）

## 未移植（非宿主行为）

- `src/index.ts`（空 `export {}`）没有可移植的宿主行为；Go 侧对应 `package.go` 的包身份。
- `docs/DETAIL.md`、`docs/DETAIL.zh.md`、`docs/preview.svg`、`docs/preview.zh.svg`、`icon.svg`、
  `locale/*.json`（8 语言）、`README.md`、`README.zh.md`、`README.i18n.yaml`：插件管理页的展示元数据，
  随已发布前端产物提供。
- `tsconfig.json`、`tsdown.config.ts`：构建配置（Go 由 `go build` 取代）。