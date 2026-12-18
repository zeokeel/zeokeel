# 平台附加说明（助理电脑里的 OfficeCLI）

下面是 OfficeCLI 官方技能的原文。在助理电脑里使用时，以下规则优先于官方原文：

- `officecli` 已经预装在 PATH 里。不要执行官方原文 "Install" / "Setup" 一节的安装脚本，也不要执行 `officecli install`、`officecli skills`、`officecli mcp` 或升级命令（会被拒绝）。
- 员工的文件放在 `/mnt/workspace`，生成的文件也保存到这里，员工才能在"我的文件"里看到和下载。
- 每条 `officecli` 命令都会直接写回文件，不需要 `open` / `save` / `close`；命令结束后 python-docx、openpyxl 等其它程序可以直接读到修改。
- **导出 PDF** 用 `office2pdf <文件> [输出目录]`（LibreOffice），不要用 `officecli view … pdf`（PDF 插件没有安装）。
- **看页面效果** 先 `office2pdf`，再 `pdftoppm -png -r 80 -f 1 -l 1 <PDF> <前缀>` 生成第一页图片；不要用 `officecli view … screenshot`、`view … html --browser` 或 `watch`（助理电脑里没有浏览器，员工也看不到预览端口）。
- Word 的目录页码、交叉引用用 `office2pdf` 导出时由 LibreOffice 重新计算；`officecli refresh` 在这里没有 Word 可用。
- 官方原文里的 `officecli load_skill <名称>` 改用 `load_skill("officecli/<名称>")` 加载（名称相同，如 `officecli/word`、`officecli/pitch-deck`）；一次只加载与当前文件最匹配的一个。`morph-ppt`、`morph-ppt-3d` 在这里没有提供，需要动画时用普通 PPT 的切换效果。
