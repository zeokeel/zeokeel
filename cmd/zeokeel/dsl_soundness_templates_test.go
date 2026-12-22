package main

import (
	"testing"

	"github.com/zeokeel/zeokeel/dsl/templates"
)

// TestTemplatesLoadLikeRuntime：每个官方模板过检查器后都能按服务端链路发布、加载、注册能力（ADR-508）。
func TestTemplatesLoadLikeRuntime(t *testing.T) {
	for _, name := range templates.Names() {
		t.Run(name, func(t *testing.T) {
			src, err := templates.Source(name)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := loadLikeRuntime(name, src); err != nil {
				t.Fatal(err)
			}
		})
	}
}
