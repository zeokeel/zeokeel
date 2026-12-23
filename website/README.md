# 官网（Hugo）

本目录是产品官网的 Hugo 站点，部署到 Cloudflare Pages。不使用外部主题、npm 或前端框架；只有自写的模板和一个 CSS 文件。

## 品牌数据

品牌名、标语、logo 只来自仓库根目录的 `brands/<brand>/`（默认 `brands/official/`），与产品本体同一来源。`scripts/build.sh` 在构建前复制：

| 来源 | 复制到（不入库） |
|---|---|
| `brands/<brand>/brand.json` | `website/data/brand.json` |
| `brands/<brand>/logo.svg` | `website/static/logo.svg`（同时用作 favicon） |
| `brands/<brand>/logo-dark.svg` | `website/static/logo-dark.svg`（暗色模式） |

模板通过 `partial "brand.html" "<键>"` 读取品牌文案（优先 `i18n[<语言>]`，再回退到顶层字段）；内容 Markdown 里用 `{{< brand >}}`（产品名）或 `{{< brand assistantName >}}` 等短代码，不要直接写产品名。`ZEOKEEL_BRAND` 选择品牌目录，`ZEOKEEL_BRANDS_DIR` 指定品牌根目录。

## 本地预览

需要 Hugo extended 0.154.5。在仓库根目录：

```sh
sh website/scripts/build.sh && hugo server --source website
```

`build.sh` 带 `--panicOnWarning`，有任何警告即构建失败。

## Cloudflare Pages 项目设置

| 设置 | 值 |
|---|---|
| Framework preset | None |
| Root directory | 仓库根目录（留空）。构建需要读取 `brands/`，不能设为 `website` |
| Build command | `sh website/scripts/build.sh` |
| Build output directory | `website/public` |
| 环境变量 | `HUGO_VERSION=0.154.5`；生产环境另设 `HUGO_BASEURL=https://<正式域名>/` |

未设置 `HUGO_BASEURL` 时，`build.sh` 使用 Cloudflare Pages 提供的 `CF_PAGES_URL`（预览部署的地址）。安全响应头在 `static/_headers`（CSP 只允许同源资源，站点不使用脚本和外部字体）。

只改 `website/` 的提交不需要跑主项目 CI；Cloudflare Pages 可在 “Build watch paths” 中设为 `website/*`、`brands/*`。

## 目录

| 路径 | 内容 |
|---|---|
| `hugo.toml` | 站点配置、菜单、语言（`zh-cn`，预留英文） |
| `content/` | 各页面正文；首页文字在 `content/_index.md` 的 front matter |
| `data/releases.yaml` | 更新日志条目，摘自 `docs/releases/<版本>.md`，新版本加在最前 |
| `layouts/` | 模板、`_partials/`、`_shortcodes/`（`brand`、`version`、`doc`） |
| `assets/css/main.css` | 唯一的样式文件（构建时压缩并加指纹） |
| `i18n/zh-cn.yaml` | 界面文字 |

发布新版本时：更新 `hugo.toml` 的 `params.latestVersion`，并在 `data/releases.yaml` 最前面加一条。

## 以后加英文

在 `hugo.toml` 打开 `languages.en` 注释，新增 `content.en/` 与 `i18n/en.yaml`，菜单按语言配置（`[languages.en.menus]`）。品牌文案自动取 `brand.json` 的 `i18n["en-US"]`。
