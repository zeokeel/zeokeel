status: done

# @deepseek-ai/dsh-experimental-liveshare-protocol（DSH v0.2.3-alpha.3）

liveshare 的线上协议与身份契约：Relay 线帧、宿主↔worker IPC 帧、身份三元组与 ACL 键、
viewer 页载入脚本（carrier）、viewer 读失败的词表。纯库包（DSH `src/index.ts` 只做 re-export，
没有 Loader 行、没有 Cordis 服务），因此只有 `PackageName`，不注册。

## 文件对照

| DSH | Go |
| --- | --- |
| `src/index.ts` | `index.go`（identity 契约以类型/函数别名从根导出；mock 不进公开面，与 `entrypoints.spec.ts` 一致） |
| `src/tunnel-protocol.ts` | `tunnel_protocol.go` |
| `src/viewer-states.ts` | `viewer_states.go` |
| `src/viewer-carrier.ts` | `viewer_carrier.go` + `viewer_carrier_install.js`（见偏差 1） |
| `src/identity/index.ts` | `identity/types.go`（`package identity`） |
| `src/identity/types.ts` | `identity/types.go` |
| `src/identity/keys.ts` | `identity/keys.go` |
| `src/identity/mock.ts` | `identity/mock.go` |
| `tests/frames/**` | `testdata/frames/**`（DSH 录制的帧，逐字节复制，作为测试输入） |
| `package.json` | `package.go` |

## 测试（spec → Go）

| DSH spec | Go 测试 |
| --- | --- |
| `tests/protocol-frames.spec.ts` | `tunnel_protocol_test.go`（`TestRecordedFrames*`、`TestRequestIdentityFieldsStayRequired`、`TestUnsupportedFrameRefusal*`、`TestMalformedTextIsRefusedWithoutPanicking`、`TestAdditiveWireFieldsRejectInvalidValues`、`TestRejectedCommandShareID`） |
| `tests/ipc-token.spec.ts` | `TestHostWorkerRequestTokens`、`TestTunnelWorkerEvents`、`TestTunnelWorkerCommandsAndShareSpecValidation` |
| `tests/share-access-state.spec.ts` | `TestCommittedAuthorityParsing` |
| `tests/protocol-utilities.spec.ts` | `TestWireHelpers`、`TestTunnelWorker*`、`TestCommittedAuthorityParsing`、`TestFrameByteOrderMatchesDSHObjectLiterals` |
| `tests/identity.spec.ts` | `identity/keys_test.go`（含 `TestEncodeURIComponentMatchesJavaScript` 的固定向量） |
| `tests/identity-mock.spec.ts` | `identity/mock_test.go` |
| `tests/entrypoints.spec.ts` | `index_test.go`（`TestPackagePublishesTheSharedContracts`、carrier 脚本形状与 `<` 转义） |
| `tests/viewer-carrier.client.spec.ts` | 见「未移植（非宿主行为）」 |

`go test -tags gtk3 -count=1 ./packages/experimental/liveshare-protocol/...` 全绿。

## 偏差

1. **carrier 脚本的文本来源**：DSH 用 `installViewerCarrier.toString()` 现取自己函数的源码文本；Go 不能返回一段
   它并不包含的 JavaScript 源码，因此把**已发布产物** `lib/index.js` 里该函数的原文逐字节存成
   `viewer_carrier_install.js`（数据资产，`go:embed`），并拼成同样的 `(${source})(${argument});`。
   `viewerCarrierScript` 的参数对象按 DSH 的 `{basePath, shareId, sessionId, readTimeoutMs}` 顺序序列化，
   只转义 `<`（`\u003c`），与 DSH 一致。用户可见后果：宿主实际下发的脚本字节等于 DSH 发布版下发的字节；
   DSH 源码检出里的 TS 原文（未打包前）与发布产物若有措辞差异，以发布产物为准——这正是浏览器实际执行的那份。
2. **`undefined` 与 `null`**：线帧里两者可区分（例如请求 `body: null` 是"有值"，缺失才是 undefined）。Go 用
   `Has…` 标志 + 指针表达；解析后 `Body any` 保留原始 JSON 值，`HasBody` 记录是否出现。
3. **IPC 帧的字段序**：DSH 的 `JSON.stringify` 保持对象字面量的键序，线字节因此有意义。Go 为每个帧/命令/事件
   实现 `MarshalJSON`，按 DSH 的构造顺序写出成员（`type` 恒在首位，`share` 按
   `tunnel-supervision.shareSpec` + `ownerIdentityRow` 的顺序）。`body` 这类"不透明负载"由发送方构造，Go 的
   map 序列化按键名排序；本包自身只发单键 body（`{error: …}`），不受影响。
4. **`Number.isSafeInteger` / `Date.parse`**：`SafeInteger` 逐条实现（整数值、\|v\| ≤ 2^53−1）；`expiresAt` 的
   可解析性按 ISO-8601 系列布局判定（RFC3339/RFC3339Nano/无时区日期时间/日期）。JS `Date.parse` 的**遗留语法**
   （如 `Jan 2, 2026`）不实现——DSH 的协议只写 ISO 时间，遗留语法不是本协议的输入。用户可见后果：一个只有
   遗留语法才能解析的 `expiresAt` 在 Go 侧被拒（DSH 接受），注册因此失败而不是带着无法核对的期限上线。
5. **`rawText`**：DSH 接受 `Buffer | ArrayBuffer | Buffer[]`；Go 的 `RawText([]byte) string` 只接字节，
   分片拼接由调用方完成（`ws` 的三种表示是 Node 通道细节）。
6. **`sendFrame` 返回 error**：DSH 丢弃 `socket.send` 的异常；Go 返回它（调用方仍可忽略）。
7. **mock provider 的 persona 数组按引用持有**：DSH 的 spec 把调用方传入的数组清空后期待下一次重定向失败；
   Go 用 `*[]MockIdentityPersona` 保留同一 slice 头，语义一致（构造函数签名因此多一个指针）。
8. **`MockIdentityProvider.authorizationUrl` 的参数顺序**：Go 用 `url.Values` 追加，键序（`code`、`state`）与
   JS 一致；URL 编码按 `application/x-www-form-urlencoded`（空格 `+`），与 `URLSearchParams` 相同。
9. **类型层**：`Branded<'TunnelRequestToken'>` 等品牌类型、`TunnelWorkerCommand`/`TunnelWorkerEvent` 的联合类型在
   Go 是带 `Type` 判别字段的单一结构体（`Frame` 是接口，各帧自带 `FrameType()`）。
10. **`identity` 子包**：DSH 的 `src/identity/*` 在 Go 是子包 `identity`（同名目录）；根包把公开的类型与函数
    以别名/包装导出，`MockIdentityProvider` 不在根包（DSH 的 `entrypoints.spec.ts` 断言它不进公开面）。

## 未移植

无。

## 未移植（非宿主行为）

- `tests/viewer-carrier.client.spec.ts`：carrier 的浏览器行为（`fetch` 拦截、`__DSH_TRANSPORT__` 的
  `stream-open`/`stream-next`/`stream-cancel` 轮询、失败标记的 carrier/remote 分类）。这是浏览器代码（DSH `src/client`
  与在页面里执行的 JavaScript），按 CONVENTIONS §3 不移植：宿主只负责把脚本原文放进页面，行为由这段脚本在浏览器里完成，
  本包的 `viewerCarrierScript` 逐字节下发它。
- `tsconfig*.json`、`tsdown.config.ts`、`README*.md`、`README.i18n.yaml`：构建脚本与文档，不移植。