package main

import (
	"testing"

	"github.com/zeokeel/zeokeel/internal/registry"
	"github.com/zeokeel/zeokeel/internal/schema/testenv"
)

// <app>.testenv.* 必须能通过 registry.Build（否则整个应用的能力注册失败，第 10.2 节）。
func TestTestEnvSpecsBuild(t *testing.T) {
	specs := testenv.New(testenv.Deps{}).Specs("crm")
	if len(specs) != 6 { // get、sync、reset、clear、seed（WP3）、effects
		t.Fatalf("能力数 = %d", len(specs))
	}
	seen := false
	for _, s := range specs {
		if _, err := registry.Build(s); err != nil {
			t.Errorf("%s: %v", s.ID, err)
		}
		seen = seen || s.ID == "crm.testenv.seed"
	}
	if !seen {
		t.Fatal("缺少 crm.testenv.seed")
	}
}
