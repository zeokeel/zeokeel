package platformmigrations

import (
	"io/fs"
	"regexp"
	"testing"
)

// 迁移文件名必须是 NNNN_name.up.sql（第 15.4 节），且全部被嵌入。
func TestEmbeddedFilesNamed(t *testing.T) {
	names, err := fs.Glob(FS, "*")
	if err != nil {
		t.Fatal(err)
	}
	re := regexp.MustCompile(`^\d{4}_[a-z0-9_]+\.up\.sql$`)
	n := 0
	for _, name := range names {
		if !re.MatchString(name) {
			t.Errorf("迁移文件名不合规: %s", name)
		}
		n++
	}
	if n == 0 {
		t.Fatal("没有嵌入任何迁移文件")
	}
}
