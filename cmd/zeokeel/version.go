package main

import (
	"fmt"
	"strings"

	"github.com/spf13/cobra"
)

func newVersionCmd(d *deps) *cobra.Command {
	return &cobra.Command{
		Use:   "version",
		Short: "版本、提交、构建时间、支持的 PG 范围、DSL 版本",
		Args:  noArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			bi := readBuildInfo()
			_, err := fmt.Fprintf(d.stdout,
				"zeokeel %s\n提交：%s\n构建时间：%s\nGo：%s\n支持的 PostgreSQL：%s\nDSL 版本：%s\n",
				bi.Version, bi.Commit, bi.BuildTime, bi.GoVersion, supportedPG, strings.Join(dslVersions, "、"))
			return err
		},
	}
}
