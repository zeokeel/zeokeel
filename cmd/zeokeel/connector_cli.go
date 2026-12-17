package main

import (
	"errors"
	"fmt"
	"io"
	"strings"

	"github.com/spf13/cobra"

	"github.com/zeokeel/zeokeel/internal/platform"
)

// `zeokeel connector import|list`：离线导入与查看连接器包（第 23.5.1.1 节，ADR-382）。
// 与沙箱基础镜像同一做法：发布物是普通 tar，拷入后导入即可，不需要网络、不需要连数据库；
// 管理后台打开"连接器目录"时按磁盘同步。

func newConnectorCmd(d *deps, g *globalFlags) *cobra.Command {
	c := &cobra.Command{Use: "connector", Short: "连接器包的导入与查看（ADR-382）", Args: noArgs}
	c.AddCommand(newConnectorImportCmd(d, g), newConnectorListCmd(d, g))
	return c
}

func newConnectorImportCmd(d *deps, g *globalFlags) *cobra.Command {
	return &cobra.Command{
		Use:   "import <zeokeel-connectors-日期.tar>",
		Short: "导入连接器发布物到 connectors.dir/<名称>/<版本>/（离线）",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			cfg, err := loadRuntimeCLIConfig(d, g)
			if err != nil {
				return err
			}
			res, err := platform.ImportConnectors(cmd.Context(), platform.ConnectorImportOptions{Dir: cfg.Connectors.Dir, TarPath: args[0]})
			if err != nil {
				if errors.Is(err, platform.ErrConnectorPackageInvalid) {
					return fmt.Errorf("连接器包不合法，已拒绝导入: %w", err)
				}
				return fmt.Errorf("导入连接器失败: %w", err)
			}
			printConnectorImport(d.stdout, cfg.Connectors.Dir, res)
			return nil
		},
	}
}

func newConnectorListCmd(d *deps, g *globalFlags) *cobra.Command {
	return &cobra.Command{
		Use:   "list",
		Short: "列出已导入的连接器及其版本",
		Args:  noArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			cfg, err := loadRuntimeCLIConfig(d, g)
			if err != nil {
				return err
			}
			pkgs, err := platform.ListConnectors(cfg.Connectors.Dir)
			if err != nil {
				return err
			}
			printConnectorList(d.stdout, cfg.Connectors.Dir, pkgs)
			return nil
		},
	}
}

func printConnectorImport(w io.Writer, dir string, res platform.ConnectorImportResult) {
	fmt.Fprintf(w, "已导入连接器发布物（sha256 %s）到 %s：\n", res.SHA256, dir)
	for _, it := range res.Items {
		state := "新导入，已设为当前版本"
		if it.AlreadyImported {
			state = "这个版本已导入过，未重复解压；已设为当前版本"
		}
		fmt.Fprintf(w, "  %s（%s）%s：%s\n", it.Title, it.Name, it.Version, state)
		for _, p := range it.Problems {
			fmt.Fprintf(w, "      注意：%s\n", p)
		}
	}
	fmt.Fprintln(w, "下一步：到管理后台「集成 → 连接器目录」设置开放范围；员工的下一次命令执行即可使用，无需重启。")
}

func printConnectorList(w io.Writer, dir string, pkgs []platform.ConnectorPackage) {
	if len(pkgs) == 0 {
		fmt.Fprintf(w, "还没有导入连接器（%s）。\n", dir)
		fmt.Fprintln(w, "用 zeokeel connector import <zeokeel-connectors-日期.tar> 导入；发布物随版本提供，不需要外网。")
		return
	}
	fmt.Fprintf(w, "已导入的连接器（%s）：\n", dir)
	last := ""
	for _, p := range pkgs {
		m := p.Manifest
		if m.Name != last {
			fmt.Fprintf(w, "  %s（%s）· 许可证 %s\n", m.Title, m.Name, m.License)
			last = m.Name
		}
		label := "      "
		if p.Current {
			label = "[当前]"
		}
		line := fmt.Sprintf("    %s %s", label, m.Version)
		if !p.ImportedAt.IsZero() {
			line += "  导入于 " + p.ImportedAt.Local().Format("2006-01-02 15:04")
			if p.Source != "" {
				line += "（" + p.Source + "）"
			}
		}
		fmt.Fprintln(w, line)
		if len(p.Problems) > 0 {
			fmt.Fprintf(w, "           注意：%s\n", strings.Join(p.Problems, "；"))
		}
	}
}

// checkConnectors 是 runtime doctor 的"连接器"检查：目录、每个连接器的当前版本是否可用。
func checkConnectors(dir string) []runtimeDoctorCheck {
	pkgs, issues, err := platform.CheckConnectorsDir(dir)
	if err != nil {
		return []runtimeDoctorCheck{{Name: "connectors", State: "warn", Detail: "读取连接器目录失败：" + err.Error()}}
	}
	if len(pkgs) == 0 && len(issues) == 0 {
		return []runtimeDoctorCheck{{Name: "connectors", State: "info", Detail: "还没有导入连接器（" + dir + "）；需要时用 zeokeel connector import 导入"}}
	}
	if len(issues) > 0 {
		return []runtimeDoctorCheck{{Name: "connectors", State: "warn", Detail: strings.Join(issues, "；")}}
	}
	var parts []string
	for _, p := range pkgs {
		parts = append(parts, p.Manifest.Name+" "+p.Manifest.Version)
	}
	return []runtimeDoctorCheck{{Name: "connectors", State: "ok", Detail: "当前版本可用：" + strings.Join(parts, "、")}}
}
