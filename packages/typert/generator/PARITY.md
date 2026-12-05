status: skip

# @deepseek-ai/dsh-typert-generator → 不做（HANDOFF §7 D4）

DSH 的 typert 代码生成器从 TypeScript 源码的 `@Remote` 装饰器生成线协议类型与 zod schema。ZeoKeel 的宿主是
Go，类型由手写的 `gateway.Register` 声明 + 各包 `remote.go` 承载，不需要从 TS 生成——生成器本身属于构建期工具，
不是运行时行为。

替代：线格式的最终依据保留为**已发布 npm 产物**里的 `lib/typert.remote-client.js`（zod），各包测试直接对照它
（见 docs/PORTING.md §5）；`packages/typert/{protocol,registry,loader}` 已移植并承载运行时契约。
