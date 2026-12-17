package search

import "testing"

func TestNewValidation(t *testing.T) {
	if _, err := New(Deps{}); err == nil {
		t.Fatal("缺少依赖应报错")
	}
}
