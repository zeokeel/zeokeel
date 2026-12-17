package main

import (
	"fmt"

	"github.com/spf13/cobra"

	"github.com/zeokeel/zeokeel/internal/config"
)

// 第 15.2 节命令表中的运维命令：files migrate、rotate-kek、user reset-password。

func newFilesCmd(d *deps, g *globalFlags) *cobra.Command {
	c := &cobra.Command{Use: "files", Short: "附件存储运维", Args: noArgs}
	var from, to string
	migrate := &cobra.Command{
		Use:   "migrate --from local --to s3",
		Short: "附件迁移：逐个复制并校验哈希，完成后切换配置（第 13.1.1 节）",
		Args:  noArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			for _, f := range []struct{ name, v string }{{"from", from}, {"to", to}} {
				if err := requireFlag(f.name, f.v); err != nil {
					return err
				}
				if err := oneOf(f.name, f.v, "local", "s3"); err != nil {
					return err
				}
			}
			if from == to {
				return fmt.Errorf("--from 与 --to 不能相同")
			}
			cfg, err := config.Load(config.Options{File: g.configFile, DefaultPath: d.defaultConfigPath, Environ: d.env()})
			if err != nil {
				return err
			}
			return runFilesMigrate(cmd.Context(), d.stdout, cfg, from, to) // filesmigrate.go
		},
	}
	migrate.Flags().StringVar(&from, "from", "", "源存储：local 或 s3")
	migrate.Flags().StringVar(&to, "to", "", "目标存储：local 或 s3")
	c.AddCommand(migrate)
	return c
}

func newRotateKEKCmd(d *deps, g *globalFlags) *cobra.Command {
	var newKEK string
	c := &cobra.Command{
		Use:   "rotate-kek --new-kek-file <文件>",
		Short: "轮换主密钥：用新 KEK 重新加密全部 DEK（P1，第 4.4 节）",
		Args:  noArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if err := requireFlag("new-kek-file", newKEK); err != nil {
				return err
			}
			cfg, err := config.Load(config.Options{File: g.configFile, DefaultPath: d.defaultConfigPath, Environ: d.env()})
			if err != nil {
				return err
			}
			return runRotateKEK(cmd.Context(), d.stdout, cfg, newKEK) // rotatekek.go
		},
	}
	c.Flags().StringVar(&newKEK, "new-kek-file", "", "新 KEK 文件（32 字节 Base64），必须已作为版本号最大的一项列在 security.kek_files 中")
	return c
}

func newUserCmd(d *deps) *cobra.Command {
	c := &cobra.Command{Use: "user", Short: "用户运维", Args: noArgs}
	var admin adminConnFlags
	var passwordFile string
	reset := &cobra.Command{
		Use:   "reset-password <用户名>",
		Short: "紧急重置管理员密码（需要 zeokeel_admin）：清除登录锁定，吊销该用户的会话与令牌",
		Args:  exactArgs("<用户名>"),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := admin.validate(); err != nil {
				return err
			}
			return runResetPassword(cmd.Context(), d, admin, args[0], passwordFile) // resetpw.go
		},
	}
	admin.register(reset)
	reset.Flags().StringVar(&passwordFile, "password-file", "", "新密码文件（不指定时交互输入两次）")
	c.AddCommand(reset)
	return c
}
