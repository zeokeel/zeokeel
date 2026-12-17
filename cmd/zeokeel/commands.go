package main

import (
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/spf13/cobra"
)

// 本文件是第 15.2 节命令表中的 dsl、app 子命令（执行体见 dslfiles.go、dslconvert.go、cliapp.go）。
//
// init、upgrade、user reset-password 以 zeokeel_admin 连接：规格配置项表没有它的地址，
// 由命令参数 --admin-url 提供，不写入配置文件（见 initcmd.go）。

func newDSLCmd(d *deps, g *globalFlags) *cobra.Command {
	c := &cobra.Command{Use: "dsl", Short: "DSL 工具（离线校验与转换，经开放 API 推送）", Args: noArgs}

	var apiGroup string
	validate := &cobra.Command{
		Use:   "validate <目录> [--api-group <域名>]",
		Short: "离线校验 DSL（第 5.2.4 节）",
		Args:  exactArgs("<目录>"),
		RunE: func(cmd *cobra.Command, args []string) error {
			if apiGroup != "" {
				if err := validateAPIGroup(apiGroup); err != nil {
					return err
				}
			}
			return runDSLValidate(cmd.OutOrStdout(), args[0], apiGroup) // dslfiles.go
		},
	}
	validate.Flags().StringVar(&apiGroup, "api-group", "", "只接受该 API 组名（默认接受任意组名）")

	var to string
	convert := &cobra.Command{
		Use:   "convert --to <版本> <目录>",
		Short: "离线转换 DSL 版本（组名保持不变，第 5.2.2 节）",
		Args:  exactArgs("<目录>"),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := requireFlag("to", to); err != nil {
				return err
			}
			if !slices.Contains(dslVersions, to) {
				return fmt.Errorf("不支持的 DSL 版本 %q（支持：%s）", to, strings.Join(dslVersions, "、"))
			}
			return runDSLConvert(cmd.OutOrStdout(), args[0], to) // dslconvert.go
		},
	}
	convert.Flags().StringVar(&to, "to", "", "目标版本，如 v1")

	var ao dslApplyOptions
	apply := &cobra.Command{
		Use: "apply <目录> --server <地址> --app <key> [--token-file <文件>] [--plan-only] [--publish] [--max-risk medium] [--write-ids] [--create --name <名称>]",
		Short: "经开放 API 把目录中的 DSL 推送到应用：保存草稿并打印迁移计划，可选发布（第 15.2 节）；" +
			"令牌取 --token-file 或环境变量 " + tokenEnv + "；发布需要人工确认时退出码为 3",
		Args: exactArgs("<目录>"),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := requireFlag("server", ao.Server); err != nil {
				return err
			}
			if err := requireFlag("app", ao.App); err != nil {
				return err
			}
			if err := validateAppKey(ao.App); err != nil {
				return err
			}
			o := ao
			o.Dir = args[0]
			return runDSLApply(cmd.Context(), cmd.OutOrStdout(), d.env(), &http.Client{Timeout: 5 * time.Minute}, o) // dslapply.go
		},
	}
	apply.Flags().StringVar(&ao.Server, "server", "", "部署地址，如 https://paas.example.com")
	apply.Flags().StringVar(&ao.App, "app", "", "应用 key")
	apply.Flags().StringVar(&ao.TokenFile, "token-file", "", "API 令牌文件（默认取环境变量 "+tokenEnv+"）")
	apply.Flags().BoolVar(&ao.PlanOnly, "plan-only", false, "只保存草稿并打印计划")
	apply.Flags().BoolVar(&ao.Publish, "publish", false, "计划风险不超过 --max-risk 时发布")
	apply.Flags().StringVar(&ao.MaxRisk, "max-risk", "medium", "允许自动发布的最高风险：low、medium、high、critical")
	apply.Flags().BoolVar(&ao.WriteIDs, "write-ids", false, "把服务端分配的稳定 ID 写回文件（保留注释与键顺序）")
	apply.Flags().BoolVar(&ao.Create, "create", false, "应用不存在时以目录内容新建（需要平台管理员令牌）")
	apply.Flags().StringVar(&ao.Name, "name", "", "--create 时的应用名称")

	var schemaOut string
	schema := &cobra.Command{
		Use:   "schema --out <目录>",
		Short: "导出各 kind 的 JSON Schema（按本部署的 API 组名生成）",
		Args:  noArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if err := requireFlag("out", schemaOut); err != nil {
				return err
			}
			return runDSLSchema(cmd.Context(), d, g, schemaOut) // cliapp.go
		},
	}
	schema.Flags().StringVar(&schemaOut, "out", "", "输出目录")

	var exportOut string
	export := &cobra.Command{
		Use:   "export <app> --out <目录>",
		Short: "导出应用当前发布版本的 DSL 原始文本（只读事务，使用 database.migrator_url）",
		Args:  exactArgs("<app>"),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := validateAppKey(args[0]); err != nil {
				return err
			}
			if err := requireFlag("out", exportOut); err != nil {
				return err
			}
			return runDSLExport(cmd.Context(), d, g, args[0], exportOut) // cliapp.go
		},
	}
	export.Flags().StringVar(&exportOut, "out", "", "输出目录")

	c.AddCommand(validate, convert, schema, export, apply)
	return c
}

func newAppCmd(d *deps, g *globalFlags) *cobra.Command {
	c := &cobra.Command{Use: "app", Short: "应用导出与导入", Args: noArgs}

	var out string
	export := &cobra.Command{
		Use:   "export <key> --out <文件>",
		Short: "导出应用（与 platform.app.export 相同的导出包，第 15.2 节）",
		Args:  exactArgs("<key>"),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := validateAppKey(args[0]); err != nil {
				return err
			}
			if err := requireFlag("out", out); err != nil {
				return err
			}
			return runAppExport(cmd.Context(), d, g, args[0], out) // cliapp.go
		},
	}
	export.Flags().StringVar(&out, "out", "", "输出文件")

	var key, admin, into string
	var replaceDraft bool
	imp := &cobra.Command{
		Use:   "import <文件> --admin <用户名> [--key <新 key>] [--into <已有应用 key> [--replace-draft]]",
		Short: "导入应用；DSL 的组名改写为本部署的组名（第 5.2.4 节）。--into 升级已有应用：只存为草稿并打印迁移计划，不导入数据",
		Args:  exactArgs("<文件>"),
		RunE: func(cmd *cobra.Command, args []string) error {
			for _, k := range []string{key, into} {
				if k != "" {
					if err := validateAppKey(k); err != nil {
						return err
					}
				}
			}
			if into != "" {
				if key != "" {
					return fmt.Errorf("--into 与 --key 不能同时使用")
				}
				return runAppImportInto(cmd.Context(), d, g, args[0], into, admin, replaceDraft) // cliapp_release.go
			}
			return runAppImport(cmd.Context(), d, g, args[0], key, admin) // cliapp.go
		},
	}
	imp.Flags().StringVar(&key, "key", "", "以新的应用 key 导入")
	imp.Flags().StringVar(&admin, "admin", "", "新建时成为新应用管理员（rol_admin）的用户名；--into 时为执行升级的用户，必填")
	imp.Flags().StringVar(&into, "into", "", "升级已有应用：导出包的 DSL 存为该应用的草稿（导出包须来自同一应用）")
	imp.Flags().BoolVar(&replaceDraft, "replace-draft", false, "--into 时覆盖该应用未发布的草稿")

	c.AddCommand(export, imp)
	return c
}

// files、rotate-kek、user 子命令见 ops_commands.go。
