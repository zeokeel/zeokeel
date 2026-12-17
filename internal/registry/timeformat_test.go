package registry

import (
	"encoding/json"
	"testing"
)

func TestCompileSchemaUsesPlatformTimeFormat(t *testing.T) {
	_, sch, err := compileSchema("t", json.RawMessage(`{"type":"object","properties":{"at":{"type":"string","format":"time"}}}`))
	if err != nil {
		t.Fatal(err)
	}
	if err := sch.Validate(map[string]any{"at": "09:30:00"}); err != nil {
		t.Fatalf("HH:MM:SS must be valid: %v", err)
	}
	if err := sch.Validate(map[string]any{"at": "09:30:00Z"}); err == nil {
		t.Fatal("offset time must be rejected")
	}
}
