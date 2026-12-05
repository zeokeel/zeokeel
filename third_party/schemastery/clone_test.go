package schemastery

import (
	"strings"
	"testing"
)

func TestCloneDetachesNodesAndMeta(t *testing.T) {
	shared := String().Default("x")
	source := Object(Field("a", shared), Field("b", Array(shared))).Volatile()
	clone := source.Clone()
	if clone.UID() == source.UID() || clone.Dict["a"] == shared {
		t.Fatal("clone shares nodes")
	}
	if clone.Dict["a"] != clone.Dict["b"].Inner {
		t.Fatal("shared reference not preserved")
	}
	clone.Meta().Delete("volatile")
	clone.Dict["a"].Meta().Set("default", "y")
	if !source.Meta().Volatile() || shared.Meta().Default() != "x" {
		t.Fatal("source mutated")
	}
	if clone.Meta().Volatile() || clone.Dict["b"].Inner.Meta().Default() != "y" {
		t.Fatal("clone edit lost")
	}
	if strings.Contains(string(clone.ToJSON()), "volatile") {
		t.Fatal(string(clone.ToJSON()))
	}
}
