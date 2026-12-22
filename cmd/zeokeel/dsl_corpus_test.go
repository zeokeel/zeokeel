package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestDSLCorpusValid：正向用例库中的每份 DSL 都过检查器，并能按服务端链路发布、加载（ADR-508）。
func TestDSLCorpusValid(t *testing.T) {
	files, _ := filepath.Glob("testdata/dslcorpus/valid/*.yaml")
	if len(files) == 0 {
		t.Fatal("正向用例库为空")
	}
	for _, f := range files {
		t.Run(strings.TrimSuffix(filepath.Base(f), ".yaml"), func(t *testing.T) {
			src, err := os.ReadFile(f)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := loadLikeRuntime("crm", src); err != nil {
				t.Fatal(err)
			}
		})
	}
}
