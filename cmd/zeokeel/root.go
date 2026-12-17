package main

import (
	"fmt"
	"io"
	"os"
	"slices"
	"strings"

	"github.com/spf13/cobra"

	"github.com/zeokeel/zeokeel/internal/brand"
)

// deps 是命令行的外部依赖（测试可替换）。
type deps struct {
	stdout, stderr io.Writer
	// stdin 用于交互输入（init 的管理员用户名与密码）；为 nil 时使用 os.Stdin。
	stdin io.Reader
	// environ 为 nil 时使用 os.Environ()。
	environ []string
	// defaultConfigPath 为空时使用 config.DefaultPath。
	defaultConfigPath string
	// hooks 是 serve 启动步骤的注入点（第 3.5 节）。
	hooks serveHooks
}

func (d *deps) env() []string {
	if d.environ != nil {
		return d.environ
	}
	return os.Environ()
}

// globalFlags 是全部子命令共享的参数。
type globalFlags struct {
	configFile string
}

func newRootCmd(d *deps) *cobra.Command {
	if d.stdout == nil {
		d.stdout = io.Discard
	}
	if d.stderr == nil {
		d.stderr = io.Discard
	}
	g := &globalFlags{}
	root := &cobra.Command{
		Use:           brand.ID,
		Short:         brand.Name,
		SilenceUsage:  true,
		SilenceErrors: true,
		Args:          noArgs,
		RunE:          func(cmd *cobra.Command, _ []string) error { return cmd.Help() },
	}
	root.SetOut(d.stdout)
	root.SetErr(d.stderr)
	root.PersistentFlags().StringVar(&g.configFile, "config", "", "配置文件路径（默认 "+brand.ConfigPath+"）")
	root.SetFlagErrorFunc(func(_ *cobra.Command, err error) error { return fmt.Errorf("参数错误：%w", err) })
	root.CompletionOptions.DisableDefaultCmd = true

	root.AddCommand(
		newServeCmd(d, g),
		newInitCmd(d, g),
		newUpgradeCmd(d, g),
		newDoctorCmd(d, g),
		newVersionCmd(d),
		newDSLCmd(d, g),
		newAppCmd(d, g),
		newFilesCmd(d, g),
		newRotateKEKCmd(d, g),
		newUserCmd(d),
		newConnectorCmd(d, g),
	)
	registerRuntime(root, d, g) // zeokeel runtime doctor|gc（runtime.go/runtime_doctor.go/runtime_gc.go）
	return root
}

// noArgs 拒绝位置参数（中文错误）。
func noArgs(cmd *cobra.Command, args []string) error {
	if len(args) > 0 {
		return fmt.Errorf("%s 不接受参数，收到 %q", cmd.CommandPath(), strings.Join(args, " "))
	}
	return nil
}

// exactArgs 要求恰好 n 个位置参数，desc 描述参数（如 "<目录>"）。
func exactArgs(desc ...string) cobra.PositionalArgs {
	return func(cmd *cobra.Command, args []string) error {
		if len(args) != len(desc) {
			return fmt.Errorf("%s 需要参数 %s，收到 %d 个", cmd.CommandPath(), strings.Join(desc, " "), len(args))
		}
		return nil
	}
}

// requireFlag 检查必填参数（中文错误）。
func requireFlag(name, value string) error {
	if value == "" {
		return fmt.Errorf("缺少必填参数 --%s", name)
	}
	return nil
}

func oneOf(flag, v string, allowed ...string) error {
	if !slices.Contains(allowed, v) {
		return fmt.Errorf("--%s 只能是 %s，当前为 %q", flag, strings.Join(allowed, " 或 "), v)
	}
	return nil
}
