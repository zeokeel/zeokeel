# brands —— 品牌源目录（每个品牌一个独立目录）

`brands/` 是品牌唯一来源。每个品牌一个子目录（官方品牌为 `official/`，以后新增品牌各自一个目录），**每个品牌目录只保留 3 个手工维护的文件**：

| 文件 | 内容 |
|---|---|
| `brand.json` | 品牌事实（`id`、`name`、`apiGroup`（DSL API 组名，合法 DNS 名且至少含一个 `.`，官方 `zeokeel.com`，ADR-456）、`shortName`、`description`、`tagline`、`subTagline`、`assistantName`、`docCreator`、`extensionName`、`extensionDescription`、`mailFrom`、`totpIssuer`、`webauthnRPDisplayName`、`oauthClientName`、`dwsAgentProduct`、`ilinkBotAgent`、`userAgent`）以及界面文案 `i18n.<locale>`（`product`、`tagline`、`subTagline`、`assistantName`、`poweredBy`、`extensionName`、`extensionPin`、`extensionDetect`） |
| `logo.svg` | 浅色源 logo（白色圆角方块 + 彩色渐变标记） |
| `logo-dark.svg` | 暗色源 logo（黑色圆角方块 + 同一份标记；与 `logo.svg` 只允许方块底色不同） |

不再提交 `i18n/*.json`、`logo-mark.svg`、`icons/`、`splash/`、`browser-extension/icons/` 等派生文件；它们都在 CMake 配置/编译期由工具从以上 3 个源文件生成到构建产物目录，不入库。品牌约定沿用 ADR-447、ADR-448、ADR-449。

## 当前状态与外置口子

现在 `brands/` 是仓库内的普通目录（当前仓库选中的品牌是 `brands/official/`）。后续若 `brands/` 拆成独立私有仓库，只需在编译阶段检出并传入：

```bash
cmake -S . -B build -DZEOKEEL_BRANDS_DIR=/path/to/private-brands -DZEOKEEL_BRAND=official
```

`internal/brand`、前端 `@zeokeel/brand`、Vite 品牌插件与生成工具都从 `ZEOKEEL_BRANDS_DIR`/`ZEOKEEL_BRAND` 解析，不需要改代码。当前仓库已应用的品牌身份（供改名工具使用）在主仓库根 `brand.applied.json`。

## 构建期生成（CMake）

```bash
cmake -S . -B build                 # 生成 internal/brand/branddata.gen.go、web/packages/brand/src/brand.gen.json、build/brand/<brand>/ 派生图形
cmake --build build -j              # 前端与后端并行编译（zeokeel 等待 web-build）
cmake --build build -j --target test  # Go 测试分片 + 前端 vitest + 浏览器扩展测试并发
```

生成链：

| 源 | 生成物（不入库） | 使用方 |
|---|---|---|
| `brands/<brand>/brand.json` | `internal/brand/branddata.gen.go`（CMake 配置阶段）<br>`web/packages/brand/src/brand.gen.json` | Go `internal/brand` 包编译期嵌入；前端 `@zeokeel/brand` 导入 |
| `brands/<brand>/logo.svg`、`logo-dark.svg` | `build/brand/<brand>/logo-mark.svg`、`icons/*`、`splash/*`、`extension-icons/icon*.png`；扩展图标复制到 `browser-extension/icons/` | Vite 品牌插件 dev/build 提供前端资源；浏览器扩展打包与 Go embed |
| `brands/<brand>/brand.json` 的 `id`/`name` | 运行时由 `internal/brand` 与 `@zeokeel/brand` 派生的技术标识（角色/库名、会话变量、环境变量前缀、DSL 扩展键与调用命名空间、导出包格式、密封前缀、事件通道、HTTP 头、指标前缀、配置与路径、存储键等） | 全仓代码 |

源 logo 规则：`logo.svg` 与 `logo-dark.svg` 的标记几何与颜色必须严格一致，只允许方块底色不同；不得使用 `currentColor`/单色/重新描画。`tools/brandassets` 只支持较简单的 SVG 子集（`viewBox`、`rect`、`circle`、`path`、`linearGradient`、`g transform`，详见 `tools/brandassets/svgrender.go`），OEM 换图时保持方形 viewBox + 满版圆角方块底 + 上述结构（或扩展 `svgrender.go`）。

## 新增/切换品牌与白标改名

1. 在 `brands/` 下新建品牌目录（例如 `brands/acme/`），只放 `brand.json`、`logo.svg`、`logo-dark.svg`；`brand.json` 的 `id` 为小写机器标识（如 `acme`），`name` 为展示名/头前缀（Pascal 风格，如 `Acme`）。
2. 若要把仓库本身改成该品牌的技术标识/静态文案，运行 `tools/brandapply`（CMake target `brand-apply`，读取当前 `brands/<brand>/brand.json` 与主仓库 `brand.applied.json`，重写受版本控制的文本/路径并更新 `brand.applied.json`；只换 logo/文案、不改 `id`/`name` 时只重新运行 CMake 即可）：
   ```bash
   cmake --build build --target brand-apply
   ```
3. 重新配置并构建：`cmake -S . -B build -DZEOKEEL_BRAND=<目录名>` 后 `cmake --build build -j --target build`（会先 `web-build` 并检查桌面端/移动端产物）。
4. 校验：`cmake --build build -j --target check-go check-web test`。
5. 浏览器扩展因 Chrome 要求目录自包含，`browser-extension/manifest.json` 的文字由 `brandapply` 同步，图标由构建期派生生成（不再提交 `browser-extension/icons/`）；部署镜像/环境变量前缀（`ZEOKEEL_*` → 新前缀）仍按品牌名检查。

默认测试断言当前仓库品牌（ZeoKeel）；`brandapply` 会同步替换测试中的旧标识，OEM 后无需手改。