# 内置应用模板

本目录存放内置应用模板（第 3.7 节），由 Go 包 `templates` 内嵌，供 `platform.app.create` 的 `template` 参数使用：

- `crm/`：客户、联系人、商机、商机明细、跟进记录、合同；角色 `sales`（本人 + 公海）、`sales_manager`（本人 + 下属 + 本部门）、`sales_director`（只读全部）；大额商机审批、赢单后自动创建合同、赢单通知、跟进提醒（第 18 章 M2 验收、第 17.3 节第 3 条）。
- `oa/`：请假、报销、用印；审批流、审批结果通知、看板与日历视图、"我的申请"、请假统计（第 18 章 M3 验收）。
- `expense/`、`contract/`、`purchase/`、`inventory/`、`asset/`、`visitor/`、`itsm/`、`project/`、`recruit/`、`inspection/`：第 14.8.2 节范围表中的模板。

每个模板目录另有（不属于 DSL，`Source` 不包含）：

- `template.yaml`：模板元数据（第 14.8.1 节），由 `MetaOf` / `ReadMeta` 读取并校验，`List` 按分类排序；
- `samples/<对象名>.yaml`：示例数据（第 14.8.1 节 "示例数据格式"），由 `Samples` 读取，`SampleRef` / `ResolveSampleValue` 换算引用与相对时间。
- 截图：`template.yaml` 的每个截图位写 `page`（应用站点页面，见 `SplitShotPage`），PNG 文件生成到被忽略的 `web/apps/console/public/template-shots/<模板>/`（不入库；仓库只保存代码）。模板或界面变化后在 `test/e2e/playwright` 运行 `ZEOKEEL_E2E_BIN=<zeokeel 二进制> pnpm shots` 重新生成（独立部署，第 14.8.1 节、ADR-026）；`TestScreenshotFiles` 在截图已生成时检查文件存在、尺寸与大小，未生成时显式 skip。

约定：

- 模板使用占位组名 `paas.example.com` 书写，不带稳定 ID；从模板创建应用时，平台按第 5.2.4 节改写组名（`dsl.RewriteAPIGroup`），保存草稿时生成稳定 ID（`dsl.AssignIDs`）。
- 目录格式与 `zeokeel dsl export` 的导出格式一致（第 5.3.3 节），每个文件一个资源，文件名等于 `metadata.name`。`templates.Source(name)` 把它们按 kind 顺序拼接为一个多文档 YAML。
- 模板名等于 `Application.metadata.name`；应用 key 与模板名不同时用 `dsl.RewriteAppKey` 改写（第 6.19.1 节）。
- 测试用全部功能（`dsl.FeaturesAll`）与真实的 CEL 检查器校验每个模板（无错误、无警告），并检查第 14.8.1 节的元数据、示例数据（条数、引用、create 输入 Schema、新建时的 CEL 规则）、UI 覆盖与第 14.8.2 节的范围；修改模板后运行 `go test -tags ne ./dsl/templates/`。`test/e2e/templates_test.go` 用真实二进制从每个模板建应用并写入全部示例数据。
- 流程中通知链接写 `link: {app: ${ workflow.definition.document.namespace }}`，不要写模板名（`RewriteAppKey` 不改写 `link.app`）。
