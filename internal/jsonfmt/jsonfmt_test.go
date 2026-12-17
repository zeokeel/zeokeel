package jsonfmt

import (
	"strings"
	"testing"

	"github.com/santhosh-tekuri/jsonschema/v6"
)

func compile(t *testing.T, schema string) *jsonschema.Schema {
	t.Helper()
	c := NewCompiler()
	doc, err := jsonschema.UnmarshalJSON(strings.NewReader(schema))
	if err != nil {
		t.Fatal(err)
	}
	if err := c.AddResource("s.json", doc); err != nil {
		t.Fatal(err)
	}
	s, err := c.Compile("s.json")
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func TestTimeIsPlainHHMMSS(t *testing.T) {
	s := compile(t, `{"type":"string","format":"time"}`)
	for _, ok := range []string{"00:00:00", "09:30:00", "23:59:59"} {
		if err := s.Validate(ok); err != nil {
			t.Errorf("%s should be valid: %v", ok, err)
		}
	}
	for _, bad := range []string{"09:30:00Z", "09:30:00+08:00", "24:00:00", "9:30:00", "09:30", "09:60:00", "09:30:00.5"} {
		if err := s.Validate(bad); err == nil {
			t.Errorf("%s should be invalid", bad)
		}
	}
}

func TestOtherFormatsAsserted(t *testing.T) {
	s := compile(t, `{"type":"string","format":"date"}`)
	if err := s.Validate("2026-13-01"); err == nil {
		t.Fatal("date format must be asserted")
	}
	s = compile(t, `{"type":"string","format":"email"}`)
	if err := s.Validate("not-an-email"); err == nil {
		t.Fatal("email format must be asserted")
	}
}
