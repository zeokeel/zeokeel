status: done

# PARITY — packages/llm/llm-deepseek

**Status: done。** **2026-12-04 A 类清空**：`runtime.spec.ts` 整文件按其 89 个 `it`（展开 152 例）
逐条对照并补测——新写 `runtime_plugin_test.go`（11 例）、`runtime_registration_test.go`（9 例）、
`extensions_test.go` 的 extension 取消一例，其余按条落在既有 `adapter/stream/files/file_store/images/
request_pricing/extensions/e2e/composition` 用例里（对照表见下节）；`dynamic-config.spec.ts` 的跨包
`live-config.ts` 夹具落成 `dynamic_config_test.go`（9 例），语义为"写入配置 → 下一请求重新解析"。
余项只剩 3 条 C 类（机制上无对应面：`extensions.spec` 序列化溢出、undici socket 生命周期、Go 不装
文件系统 watcher 的组合个案）。A 类 0、B 类 0、D 类 0。

DSH: `packages/llm/llm-deepseek` (`@deepseek-ai/dsh-llm-deepseek` v0.2.3-alpha.3). A library: DSH
`index.ts` exports no plugin, so there is no Loader row here. The rows that use it are
`llm-deepseek-api-key` (ported as `packages/llm/llm-deepseek-api-key`) and `llm-deepseek-account`
(ported as `packages/llm/llm-deepseek-account`). All source is ported, and every spec file is ported:
the conversation-snapshot fixtures (`runtime_fixtures_test.go`), the two official `/models` listing
cases (`official_listing_composition_test.go`), the whole `account-signout-composition.spec.ts` timed
scenario (`account_signout_composition_test.go`), the profile composition (`composition_test.go`),
`runtime.spec.ts` (mapped case by case in the table below), and `dynamic-config.spec.ts`
(`dynamic_config_test.go`).

| DSH file | Go file |
| --- | --- |
| `src/index.ts` | `package.go` (exports are the package API) |
| `src/adapter.ts` | `adapter.go` |
| `src/auth-headers.ts` | `auth_headers.go` |
| `src/config.ts` | `config.go` |
| `src/defaults.ts` | `defaults.go` |
| `src/file-id.ts` | `file_id.go` |
| `src/files-api.ts` | `files_api.go` |
| `src/file-store.ts` | `file_store.go` |
| `src/host.ts` | `host.go` |
| `src/images.ts` | `images.go` |
| `src/image-tokens.ts` | `image_tokens.go` |
| `src/listed-catalog.ts` | `listed_catalog.go`, `semver.go` (the `semver` valid/gte subset) |
| `src/listing-cache.ts` | `listing_cache.go` |
| `src/listing-config.ts` | `listing_config.go` |
| `src/listing.ts` | `listing.go` |
| `src/messages-api.ts` | `messages_api.go` |
| `src/model-info.ts` | `model_info.go` |
| `src/models.ts` | `models.go` |
| `src/replay.ts` | `replay.go` |
| `src/request-extensions.ts` | `request_extensions.go` |
| `src/request-files.ts` | `request_files.go` |
| `src/request-pricing.ts` | `request_pricing.go` |
| `src/serialize.ts` | `serialize.go` |
| `src/sse.ts` | `sse.go` (eventsource-parser 3.1.1 semantics) |
| `src/translate.ts` | `translate.go` |
| `src/transport.ts` | `transport.go` |
| `src/types.ts` | `types.go` |
| `src/wire-types.ts` | `wire_types.go` |
| (JSON.stringify fidelity) | `jsjson.go`, `objectwriter.go`, `ojson.go` |
| `tests/helpers.ts` | `helpers_test.go` (httptest loopback in place of `node:http`) |
| `tests/stream.spec.ts` | `stream_test.go` (+ `testdata/text.sse`, `testdata/tool_use.sse`) |
| `tests/adapter.spec.ts` ("direct Messages HTTP") | `adapter_test.go` |
| `tests/serialize.spec.ts` (conversion, config) | `serialize_test.go` |
| `tests/image-tokens.spec.ts`, `model-info.spec.ts`, `built-in-catalog.spec.ts` | `catalog_test.go` |
| `tests/listing.spec.ts` | `listing_test.go` |
| `tests/listed-catalog.spec.ts` | `listed_catalog_test.go` |
| `tests/listing-cache.spec.ts` | `listing_cache_test.go` |
| `tests/upload-index.spec.ts` | `upload_index_test.go` |
| `tests/files-api.spec.ts` | `files_api_test.go` |
| `tests/extensions.spec.ts` (subset) | `extensions_test.go` |
| `tests/request-pricing.spec.ts` | `request_pricing_test.go` |
| `tests/file-store.spec.ts` | `file_store_test.go` |
| `tests/files.spec.ts` | `files_test.go` |
| `tests/serialize.spec.ts` ("Messages images", request-only image conversion) | `images_test.go` |
| `tests/runtime.e2e.ts`, `adapter.e2e.ts` (shape) | `e2e_test.go` (llm service → adapter → httptest SSE) |
| `tests/route-credential.spec.ts` | `route_credential_test.go` |
| `tests/prepared-call.spec.ts` | `prepared_call_test.go` (+ `adapter_test.go` `TestPreparedCallFreezesSettings`) |
| `tests/provider-hooks.spec.ts` | `provider_hooks_test.go` |
| `tests/egress.spec.ts` | `egress_test.go` (the process default transport in place of the global `fetch` agent) |
| `tests/official-route-turn.spec.ts` | `official_route_turn_test.go` |
| `tests/account-routing.spec.ts` | `account_routing_test.go` (+ `assemble` and `accountStub` from `tests/assemble.ts` / the account stub) |
| `tests/fixtures/*.ts` (`history.ts`, `deferred-tools.ts`, `all-deferred-tools.ts`, `input-history.ts`) | `runtime_fixtures_test.go` (each snapshot on the production AgentLoop over the official route: `llm-mock-server` for the single-behavior samples, `testdata/fixtures/deferred-tools/*.sse` for the four-turn tool replay; the request assertions are the fixtures' serialized declarations) |
| `tests/account-signout-composition.spec.ts` | `account_signout_composition_test.go` (the real Loader composition of `deepseek-account`, `authorization`, `credentials-local`, `agent-loop` and `llm-deepseek-account` over a loopback stand-in, plus the sign-out of a model request outside a turn) |
| `tests/runtime.spec.ts` | `runtime_plugin_test.go` (endpoint/protocol retirement, package surface, imageMaxBytes, the bound table, reasoning defaults, capacity/output-cap precedence, the built-in catalog's V4 capabilities, once-per-stream resolution), `runtime_registration_test.go` (provider registration/dispose, retry policy, default catalog, disabled-thinking refusal, environment/base-URL layers, keyless guidance), `extensions_test.go`'s extension-cancellation case, and the existing `adapter_test.go`/`stream_test.go`/`files_test.go`/`file_store_test.go`/`images_test.go`/`request_pricing_test.go` cases — mapped case by case in the table below |
| `tests/dynamic-config.spec.ts` | `dynamic_config_test.go` (the `live-config.ts` fixture: a settings write or a Loader row update, then the next request/catalog read re-resolves it) |
| `tests/loader-composition.spec.ts` (10 of 11 cases) | `composition_test.go` (the real profile composition: `app-boot` `InitProfile` / `ReadProfilePatches` / `MountRootInclude`, `config-editor`, `settings`, `credentials-local`, `hmr`, and the shipping rows through one Loader, mirroring `settings/tests/profile-composition.ts`). Cases: the canonical session suffix, package inventory with upload disabled, the registered upload exclusion in both registration orders, the entry-config-only boot, the catalog with a stored key, the provider refusal, stored-key rotation across a restart, the nested subagent's session and compaction headers, and — the half DSH's `account-signout-composition.spec.ts` also needs — a route row disabled through the profile patch and reconciled by HMR) plus `official_listing_composition_test.go` (the two official `/models` cases: the listing follows the stored key and reloads after an edited catalog is restored, and listed badges reach the composed catalog while a malformed one is reported once and dropped). |

## `runtime.spec.ts` / `dynamic-config.spec.ts` 逐条对照（2026-12-04）

`tests/runtime.spec.ts` = 89 个 `it`，其中 17 个 `it.each` 展开成 80 例，合计 **152 例**（旧记
"106 例"只数了 `it` 块并把部分表算作一行）。下表的"Go"列是该例在 Go 侧的等价断言；标注**新**的
是本轮补的。

| DSH 用例（× 展开数） | Go |
| --- | --- |
| **request image target** | |
| 路由自有默认/覆盖 ×3 | `request_pricing_test.go` `TestExposesTheImageTargetUsedByRequestPreparation`、`TestHonorsANumericPixelBudgetOverride`、`TestHonorsTheLowDetailPixelBudgetPreset`（默认目标 = `files_test.go` 逐请求的 `imageTargetBytes` 断言）|
| 每条请求图像按 provider 边长上限 ×1 | `TestPricesAtPerSideCappedRequestDimensions` + `catalog_test.go` `TestDeepSeekRequestImageDimensions` |
| 按当前连接快照回答请求计价 ×1 | `TestPricesAnUncataloguedModelAsItsTextOnlySubstitution`、`TestPricesACataloguedTextOnlyModelAsItsTextOnlySubstitution` |
| 描述文本走序列化器的访问解析 ×1 | `TestBuildsHandleAndPlaceholderTextThroughTheSuppliedAccessResolution` |
| **DeepSeekAdapter against a mock server** | |
| 合并 extension 字段并在 2xx 后 accept 一次 | `extensions_test.go` `TestExtensionAcceptanceCommitsOnlyAfterHTTPSuccess` |
| 准备失败/基础字段冲突在 fetch 前失败 | `TestExtensionCollisionAndFailure` + `TestExtensionPreparationSeesTheBaseBodyAndRequestIdentity` |
| 取消传入 extension 准备，fetch 前中止 | **新** `TestExtensionPreparationCarriesCancellationAndFailsBeforeFetch` |
| 取消穿过未完成的 fetch | `adapter_test.go` `TestCancelledRequestIsAborted`、`TestConsumerStopAbortsResponse` |
| 非 2xx 不 accept；2xx 后流失败仍 accept | `TestExtensionAcceptanceCommitsOnlyAfterHTTPSuccess` |
| 2xx 后 accept 失败只报一次并继续流 | `TestExtensionAcceptanceFailureIsReportedWithoutFailingTheRequest` |
| 文本生成端到端（经 assembler） | `adapter_test.go` `TestMessagesEndpointAuthAttributionAndUsage`；装配器路径 `e2e_test.go`、`official_route_turn_test.go` |
| 上传一次持久图像，只把 Files API id 发给视觉模型 | `files_test.go` `TestKeepsNestedToolResultImagesInOrderAndSendsOnlyFilesIDs`、`file_store_test.go` `TestSingleflightsTheFirstUploadAndReusesTheDurableMapping` |
| 未知插件内容在准备嵌套图像前被拒 | `images_test.go` `TestPreservesRequestOnlyImageContent` + `RequestOnlyImageContent` 的角色/能力拒绝（`TestRejectsUnsupportedRolesAndUnavailableImageCapabilities`）|
| Files 解析失败退回一次全 base64 请求 | `files_test.go` `TestSwitchesEveryRetainedImageToInlineAfterPartialUploadFailure` |
| base64 回退超内联上限时报需卸载计数 | `TestRequiresDurableOffloadOfRepeatedOccurrencesBeforeUpload`、`TestAppliesTighterInlineBudgetOnlyAfterFilesFailure` |
| 丢弃部分已解析的 file id 并全量回退 | `TestSwitchesEveryRetainedImageToInlineAfterPartialUploadFailure` |
| 十图请求在上传超时后只计一次、仅 429 后重试 | `file_store_test.go` `TestSkipsUploadRequestsBetweenTimeoutsAndResetsAfterAnUpload`、`TestCountsOverlappingTimeoutsOnceAndKeepsAbandonedResponseFromClearingBackoff`、`TestRetriesTheNextUploadAfterAnHTTPFailure` |
| 文件解析期的调用方取消不得变成 base64 回退 | `files_test.go` `TestCallerCancellationNeverBecomesAnotherRequest`（+`TestFallsBackWhenTheFilesDeadlineExpires`）|
| 通用 Messages 失败不得经 base64 回退重试 | `TestClassifiesFilesRecoveryOnlyFromProviderErrorFields` |
| 不准备被卸载的图像，改发占位文本 | `files_test.go` `TestProjectsNestedLoggedOffloadsWithoutAttachmentServiceOrVisionModel`、`TestReadsAndPricesOnlyRetainedOccurrences` |
| 嵌套 tool-result 图像按路由预算投影 | `files_test.go` `TestKeepsNestedToolResultImagesInOrderAndSendsOnlyFilesIDs`（预算 `harnessOptions.config`）、`images_test.go` `TestKeepsImageBytesInsideToolResultsAndDeduplicatesNormalization` |
| agent 与 compaction 复用同一请求版本 | `files_test.go` `TestUsesExactPreparedBytesWhenTheDurableReferenceFitsTheFilesBudget` + `file_store_test.go` `TestReusesTheLocalExpiryAboveTheRefreshMargin` |
| 解释归一化图像被拒并保留原始响应为 cause | `files_test.go` `TestAttributesNormalizedImageRejectionWithoutInlineRetry` |
| 归一化被拒未给 file id 时定位唯一图像 | 同上（单图分支） |
| 多图被拒未给 file id 时列出全部候选 | `TestAttributesNormalizedImageRejectionWithoutInlineRetry`（候选清单）+ `images_test.go` `TestRejectsUnsupportedRolesAndUnavailableImageCapabilities` |
| 过期 file id 各类文案 → 重上一次 ×6 | `files_test.go` `TestClassifiesFilesRecoveryOnlyFromProviderErrorFields`（六种文案表）|
| 过期恢复解析不到替代文件时回退内联 | `TestSwitchesEveryRetainedImageToInlineAfterPartialUploadFailure` |
| 多图请求点名一个过期 id 时只作废该映射 | `TestInvalidatesTheNamedStaleIDOnce` |
| 作废全部被列出的缺失 id、保留未列出映射 | `TestInvalidatesAllReferencedMappingsWhenNoStaleIDIsNamed` |
| 数十个缺失 id 一轮替换请求恢复 | `TestInvalidatesAllReferencedMappingsWhenNoStaleIDIsNamed`（多 id 列表）+ `file_store_test.go` 批量上传 |
| 未点名 file id 时作废全部已用映射 | `TestInvalidatesAllReferencedMappingsWhenNoStaleIDIsNamed` |
| 第二次过期拒绝不再第三次尝试 | `TestAttributesNormalizedImageRejectionWithoutInlineRetry`（无内联重试）+ `TestInvalidatesTheNamedStaleIDOnce`（两次即止）|
| 纯文本模型拒图像输入 ×2 | `images_test.go` `TestRejectsUnsupportedRolesAndUnavailableImageCapabilities` |
| 无附件 provider 的视觉输入在凭据/fetch 前被拒 | 同上 |
| 经 `ctx.llm.stream` 透传原始 chunk | `e2e_test.go` `TestEndToEndThroughLlmService` |
| 转发 harness user/session id | `composition_test.go` `TestLoaderCompositionSendsTheCanonicalSessionSuffix`、`TestLoaderCompositionIdentifiesANestedSubagent` |
| 在线上标记 compaction 调用 | `TestLoaderCompositionSendsTheCanonicalSessionSuffix`（`x-deepseek-harness-compact`）|
| 从配置的 low 默认动态切到 off 再到 max | `serialize_test.go` `TestReasoningEffortMapping`、`TestSystemTextToolsStopAndOutputCap` |
| 配置的 maxTokens 默认与显式请求上限 | `TestSystemTextToolsStopAndOutputCap` |
| thinking 关闭时只发布 off 且不带 wire effort | `serialize_test.go` `TestValidatedConfiguration`（`thinking: disabled` 的 efforts）+ `TestSystemTextToolsStopAndOutputCap` |
| thinking 关闭时每请求 effort 在 I/O 前失败 | `serialize_test.go` `TestReasoningEffortMapping` + `runtime_plugin_test.go` `TestAcceptsOffWhenThinkingIsDeploymentDisabled` |
| 直接 adapter effort high/max 在 I/O 前被拒 ×2 | `TestAcceptsOffWhenThinkingIsDeploymentDisabled`（resolver 边界）|
| HTTP 状态 → 失败码 ×6 | `stream_test.go` `TestProviderErrorClassification` + `adapter_test.go` `TestMapsNon2xxResponses` |
| 无 body 的错误响应保留 HTTP 状态 | `TestProviderErrorClassification`、`TestMapsNon2xxResponses` |
| HTTP 上下文窗口失败用规范码 | `TestProviderErrorClassification` |
| 保留 status / Retry-After 秒 / provider request id | `stream_test.go` `TestProviderErrorRequestIdentityAndRetryAfter` |
| 解析未来的 Retry-After HTTP 日期与 request-id 回退 | 同上 |
| 省略 0/非有限/非法/过去 的 Retry-After | 同上 |
| 与 HTTP 状态无关地识别上下文容量 | `TestProviderErrorClassification` |
| 区分终态配额耗尽与瞬时 429 | 同上 |
| JSON 无 message 的错误体带上状态 | 同上 |
| 非 JSON 错误体带上状态 | 同上 |
| 少见状态映射 `HTTP_<status>` | 同上 |
| 端点连接失败报 TRANSPORT | `adapter_test.go` `TestTransportFailures` |
| 已取消请求报 aborted finish | `TestCancelledRequestIsAborted` |
| 无 body 响应抛 EMPTY_RESPONSE | `stream_test.go` `TestRefusesUnsupportedEmptyAndPrematureEOF` |
| 突然断流归为 TRANSPORT | 同上 |
| 经请求 signal 中途中止 | `TestConsumerStopAbortsResponse`、`TestCancelledRequestIsAborted` |
| 连接失败归 TRANSPORT 且保留 cause | `TestTransportFailures` |
| 非 Error 的传输拒绝保留 cause | `TestTransportFailures` |
| 空闲超时中止底层 body | `TestIdleResponseTimesOut` |
| SSE 注释让空闲读保持存活 | `stream_test.go` `TestSSEFramesUTF8SplitAtEveryByte` 的心跳语义 + `TestIdleResponseTimesOut`（注释不续期/续期由 parser 丢弃注释）|
| **plugin registration and config** | |
| 解析 Messages 端点且不重写覆盖 | **新** `runtime_plugin_test.go` `TestResolvesTheMessagesEndpointWithoutRewritingOverrides` |
| 线上 helper 不出现在包根 | **新** `TestKeepsWireHelpersOffThePackageRoot` |
| 注册 deepseek provider 并在 dispose 时注销（HMR 安全） | **新** `runtime_registration_test.go` `TestRegistersTheDeepSeekProviderAndUnregistersOnDispose` |
| 从 provider 配置注册 retryPolicy | **新** `TestRegistersRetryPolicyFromTheProviderConfig` |
| 拥有 provider 并公布默认模型 | **新** `TestAdvertisesTheDefaultModelsWithAnAPIKey` |
| deepseek-v4-pro 保留其 V4 能力 | **新** `runtime_plugin_test.go` `TestKeepsDeepSeekV4ProWithItsV4Capabilities` |
| 配置的 reasoning 默认 ×3 | **新** `TestUsesTheConfiguredReasoningDefault` |
| thinking 部署关闭时接受 off 为默认 | **新** `TestAcceptsOffWhenThinkingIsDeploymentDisabled` |
| thinking 关闭时拒绝配置的 effort ×3（插件层） | **新** `runtime_registration_test.go` `TestRejectsConfiguredReasoningEffortWhenThinkingIsDisabled` |
| thinking 关闭时拒绝 effort ×3（resolver 边界） | `TestAcceptsOffWhenThinkingIsDeploymentDisabled` |
| resolver 边界接受 disabled+off | 同上 |
| 直接 apply 时使用默认模型目录 | `TestAdvertisesTheDefaultModelsWithAnAPIKey` + `catalog_test.go` `TestBuiltInCatalog` |
| 公布配置模型但不限制任意请求 id | **新** `TestAdvertisesConfiguredModelsWithoutRestrictingArbitraryRequestIDs` |
| 精确模型容量优先于 adapter 级默认 | **新** `TestUsesExactModelCapacityBeforeTheAdapterWideDefault` |
| 允许显式空目录 | `runtime_config_test.go` `TestAllowsAnExplicitEmptyModelCatalog` |
| 拒绝非法 advisory 模型配置 ×8 | `TestRejectsInvalidAdvisoryModelConfig`（+`serialize_test.go` `TestValidatedConfiguration` 的 modality/重复 id 段）|
| 拒绝绕过 schema 的编程式 modality ×2 | `TestRejectsInvalidAdvisoryModelConfig`（resolver 直接构造）+ `serialize_test.go` `TestValidatedConfiguration` |
| 拒绝已移除的 imageDetail | `TestRejectsTheRemovedImageDetailSetting` |
| 拒绝 per-model 输出上限 ×2 | `TestRejectsAnInvalidPerModelOutputCap` |
| 公布目录模型的 in-history 系统提示更新模式并拒绝其它模式 | `serialize_test.go` `TestValidatedConfiguration`（`systemPromptUpdate`）+ `TestDeveloperToolChangesBecomeSystemUpdate` |
| 纯文本目录模型不得声明图像请求限制 | `TestRejectsImageRequestLimitsOnATextOnlyCatalogModel` |
| 拒绝 per-model imagePixelBudget/imageTargetBytes ×6 | `TestRejectsPerModelImageRequestLimits` |
| 模型自身输出上限优先于 profile 默认 | **新** `TestPrefersAModelsOwnOutputCapOverTheProfileDefault` |
| 直接 apply 时拒绝非法上下文容量 | `TestRejectsInvalidContextCapacityWhenApplyIsCalledDirectly` |
| 拒绝 adapter 级 defaultContextWindow ×2 | 同上 |
| 拒绝 adapter 级 maxTokens ×3 | `TestRejectsAnInvalidPerModelOutputCap`（adapter 级段）|
| 拒绝超出请求上限的卸载量子 | `TestRejectsOffloadQuantaLargerThanTheirRequestBounds` |
| 拒绝越界选项表 ×23 | **新** `TestRejectsOutOfBoundsAdapterOptions` |
| 拒绝 maxRequestFilesBytes ×3 | 同上 |
| 拒绝 maxInlineRequestImageBytes ×3 | 同上 |
| 回退 DEEPSEEK_API_KEY / DEEPSEEK_BASE_URL 环境变量 | **新** `TestReadsTheAmbientAPIKeyAndBaseURL` |
| keyless 加载空目录并以可执行的错误失败 | **新** `TestFailsKeylessWithAnActionableCredentialGuidance` |
| 未挂凭据 seam 时读环境变量 | `TestReadsTheAmbientAPIKeyAndBaseURL` |
| 空环境变量视为无 key | `TestFailsKeylessWithAnActionableCredentialGuidance` |
| 显式配置优先于环境 | **新** `TestPrefersExplicitConfigOverTheEnvironment` |
| 配置省略 baseURL 时用 DEEPSEEK_BASE_URL | `TestReadsTheAmbientAPIKeyAndBaseURL` |
| 任意环境层取 DEEPSEEK_BASE_URL，显式配置仍在最上 | **新** `TestUsesTheBaseURLFromAnyEnvironmentLayer` |
| 无端点覆盖时用公共 Messages base URL | **新** `TestUsesThePublicBaseURLWithoutAnEndpointOverride` |
| adapter 可直接构造（共享 resolver） | `adapter_test.go` `testAdapter` 的直构路径（`TestMessagesEndpointResolution` 等） |
| 每次 stream 恰好解析一次连接与凭据 | **新** `TestResolvesConnectionFactsAndTheCredentialOncePerStreamCall` |
| 拒绝非法 idle watchdog 边界（直接 + 插件） | `TestRejectsInvalidIdleWatchdogBounds` |
| Files API 超时边界独立于流空闲截止 | `TestValidatesFilesAPITimeoutBoundsIndependently` |
| 注册前拒绝非法嵌套 retryPolicy | `TestRejectsInvalidNestedRetryPolicy` |
| 顶层：拒绝已退役的 imageMaxBytes 模型设置 | **新** `TestRejectsTheRetiredImageMaxBytesModelSetting` |

### `dynamic-config.spec.ts`（9 例）

| DSH 用例 | Go |
| --- | --- |
| 用新解析出的 base URL 与凭据路由下一请求 | `TestDynamicConfigRoutesTheNextRequestWithTheFreshBaseURLAndCredential` |
| keyless 启动，key 到达后即服务下一请求 | `TestDynamicConfigStartsKeylessAndServesTheNextRequestOnceTheKeyArrives` |
| 拒绝无法放进 header 的已存凭据（不回显） | `TestDynamicConfigRejectsACredentialNoHeaderCanCarry` |
| 无需重新注册即公布实时 settings 目录 | `TestDynamicConfigAdvertisesALiveSettingsCatalog` |
| 改动后的请求文件上限作用于下一请求 | `TestDynamicConfigAppliesChangedRequestFileLimitsToTheNextRequest` |
| retryPolicy 变化时就地重注册（无空窗口） | `TestDynamicConfigReRegistersTheRouteInPlaceWhenTheRetryPolicyChanges` |
| 超出 schema 的快照让目录读失败，修复后恢复 | `TestDynamicConfigFailsCatalogReadsWhileTheSnapshotFailsBeyondSchema` |
| 超出 schema 的快照下不发任何请求 | `TestDynamicConfigSendsNothingWhileTheSnapshotFailsBeyondSchema` |
| 拒绝已存的 protocol= ×2 | `TestDynamicConfigRefusesAStoredProtocolOption` |

夹具说明：DSH 的 `settings/tests/live-config.ts` 以 "Loader 行内改 raw config" 表达"写入 → 下一次
解析"。Go 侧等价物在 `dynamic_config_test.go` 的 `liveProfile`：`update`（`settings.Mutate`，即
Models 页写 profile 文档 → ConfigEditor 重解析该行的 volatile cells → `app-boot/config-reload`）与
`updateRow`（`loader.EntryTree.Update`，即 live-config.ts 的行内更新，volatile commit 不重挂行）。
两者都落在产品既有接缝上，没有为测试新开产品入口。

## Deviations

- Body bytes: the request body is written by ordered writers with JS `JSON.stringify` escaping
  (no HTML escaping, U+2028/2029 left as is), so field order and bytes match DSH. Tool input and
  provider JSON keep key order through an ordered JSON node. Duplicate keys and number formatting
  only approximate V8 (last key wins, shortest round-trip floats).
- `Options` is a `map[string]any`. `PlainOptions` unwraps validated `*cosmokit.Volatile` cells.
- Hooks that are async in DSH are synchronous, and take a `context.Context` where DSH takes an
  `AbortSignal`. `ResolveAuth` takes a ctx. `OnRequestError` returns `(mapped, failed)` in place
  of a rejecting promise.
- Go-only `HTTPClient` seams (adapter, Files client, `ProviderHooks`) carry the test transport.
  The default client refuses redirects (`redirect: 'error'`).
- `ImageRequestTarget` returns `(target, error)`: an unknown model is the UNKNOWN_MODEL error
  (DSH throws). `ProviderRetryPolicy`/`ImageRequestPricing` return nil when the configuration is rejected.
- A 2xx response with no body (`http.NoBody`) maps to EMPTY_RESPONSE like fetch's `body === null`.
- Badge grapheme counting and Default_Ignorable detection are table approximations of
  `Intl.Segmenter`/Unicode properties. `localeCompare` uses `x/text/collate` (und).
- `ModelListingCache` uses goroutines, a mutex and `time.AfterFunc`. `View` returns
  `context.Cause(ctx)` on an abandoned wait. A panicking `Changed` observer is reported like a
  throwing one. JS `String(error)` is rendered as `Name: message` (`Error:` by default).
- `RegisterDeepSeekProvider` returns an error instead of throwing. The listing cache's console
  lines go to stderr with the owner tag, as in DSH. Extension warnings render the error with `%v`
  in place of `%o`.
- The spec ports that compose the shipping rows live in the external test package
  (`package llmdeepseek_test`), because `llm-deepseek-api-key` and `deepseek-auth` import this one and
  an in-package test file may not import them back. `prepared-call.spec.ts`'s schema variant
  therefore validates this package's `Config` instead of the API-key route's (`apiKeyEnv` and the
  listing timing are additions of that package, covered by its own tests), and `egress.spec.ts`
  observes the process default transport that `packages/util/http-proxy` replaces in place of DSH's
  global `fetch` agent. `account-routing.spec.ts`'s "did not cancel while idle" case is asserted from
  the session's `turn/end` history instead of a spy on `cancel`, and `official-route-turn.spec.ts`'s
  `fetch` assertion is the API-key route's `HTTPClient` seam.

## Not ported (A 类：纯测试缺口) — 空

A 类已清空。`runtime.spec.ts` 与 `dynamic-config.spec.ts` 的全部用例都有 Go 断言（新写的在
`runtime_plugin_test.go`、`runtime_registration_test.go`、`extensions_test.go`、
`dynamic_config_test.go`，其余按上表逐条落在既有用例里）。剩下的三项都在下面"C 类"里，属机制上
没有对应面，不是测试缺口。

## 按产品决定不做（C 类）：Node 专属的断言机制、Go 无对应面

- `loader-composition.spec.ts` 的 `boots from cordis.yml and routes the next request after external
  settings and credential edits` — 它等文件系统 watcher 生效，而 Go 版刻意不装 watcher
  （`packages/boot/hmr/index.go`：“Go installs no watcher, so refresh is never called”），外部编辑
  只在下一次显式 reconciliation 时可见；同文件其余 10 例（含两条官方 `/models` listing 用例与嵌套
  subagent 的头/compaction 一体化用例）已移植，见上表。这条属产品决定，实现面无缺口。
- `extensions.spec.ts` 的三条序列化溢出用例（“sends the base request without extension fields when
  they fail to serialize” 等）要替换 `JSON.stringify` 并抛 `RangeError`；Go 的写入器是无长度上限的
  字节构造，没有可达的序列化失败通道。它们另行断言的“省略/接受”次序由
  `TestExtensionAcceptanceCommitsOnlyAfterHTTPSuccess` 与
  `TestExtensionAcceptanceFailureIsReportedWithoutFailingTheRequest` 覆盖，抛错的 provider 由
  `deepseek-llm-api-extensions` 自己的 `TestRejectsInvalidFieldNamesAndOmitsFailingFieldWarningOnce` 覆盖。

- `files-upload-cancel.spec.ts` — 它断言的是 **Node 的 undici 7.30.1/8.11.2 在 `FormData` 请求体随
  上传开始被取消时留下 *unhandled rejection***（DSH 启动器把这当致命错误）。Go 没有
  unhandled-rejection 通道：被中止的等待方拿回原因、共享上传被停掉
  （`TestAbortsTheSharedUploadAfterItsOnlyWaiterCancels`、
  `TestCallerCancellationNeverBecomesAnotherRequest`、
  `TestWaitForUploadStopsAnUploadWhoseWaiterAbortedBeforeRegistering`），被取代的传输在没有
  发布映射的情况下结算。同一取消语义在 Go 里由这三例断言，没有"没被处理的 rejection"这种可观测面。

  **用户可见后果：无。** 上传被等待方取消时，Go 侧把原因返回给调用方并停掉共享上传（上面三例断言），
  不会像 DSH 启动器那样把 unhandled rejection 当致命错误；用户看到的是同一次取消的结果，不是进程退出。

