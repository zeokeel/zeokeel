package officekit

import (
	"testing"

	"github.com/zeokeel/zeokeel/third_party/schemastery"
)

// resolvedConfig is DSH `Config(overrides)`: schema defaults plus overrides.
func resolvedConfig(t *testing.T, overrides map[string]any) Config {
	t.Helper()
	if overrides == nil {
		overrides = map[string]any{}
	}
	value, err := ConfigSchema.Validate(overrides)
	if err != nil {
		t.Fatal(err)
	}
	var config Config
	if err := schemastery.Decode(value, &config); err != nil {
		t.Fatal(err)
	}
	return config
}

func codeOf(err error) OfficeKitErrorCode {
	if e, ok := err.(*OfficeKitError); ok {
		return e.Code
	}
	return OfficeKitErrorCode(errorCode(err))
}
