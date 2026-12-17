package main

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/zeokeel/zeokeel/internal/schema/dsl"
)

// runDSLConvert 离线转换目录下（递归）全部 DSL 文件（*.yaml、*.yml）到版本 to（第 5.2.2 节）：只改 apiVersion 的版本，
// 组名保持输入中的组名。先转换全部文件，任一文件出错时报错且不改写任何文件；之后就地改写有变化的文件并打印。
func runDSLConvert(w io.Writer, dir, to string) error {
	type change struct {
		path, rel string
		data      []byte
		mode      fs.FileMode
	}
	var changes []change
	var errs []error
	err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		ext := strings.ToLower(filepath.Ext(path))
		if d.IsDir() || (ext != ".yaml" && ext != ".yml") {
			return nil
		}
		rel, _ := filepath.Rel(dir, path)
		src, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		out, changed, ds := dsl.ConvertVersion(src, to)
		if ds.HasErrors() {
			errs = append(errs, fmt.Errorf("%s: %w", rel, ds.Errors()))
			return nil
		}
		if changed && !bytes.Equal(out, src) {
			info, err := d.Info()
			if err != nil {
				return err
			}
			changes = append(changes, change{path: path, rel: rel, data: out, mode: info.Mode().Perm()})
		}
		return nil
	})
	if err != nil {
		return fmt.Errorf("读取 DSL 目录: %w", err)
	}
	if len(errs) > 0 {
		return fmt.Errorf("转换失败，未改写任何文件：%w", errors.Join(errs...))
	}
	for _, c := range changes {
		if err := os.WriteFile(c.path, c.data, c.mode); err != nil {
			return fmt.Errorf("写入 %s: %w", c.rel, err)
		}
		fmt.Fprintf(w, "已转换 %s\n", c.rel)
	}
	fmt.Fprintf(w, "共转换 %d 个文件（目标版本 %s）\n", len(changes), to)
	return nil
}
