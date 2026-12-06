package configeditor

import (
	"testing"

	cordis "github.com/zeokeel/zeokeel-kernel"
)

// A describe pass can run while the composition is still half-mounted (a stdio
// app activates its settings forms before the loader service is available). A
// missing loader must read as "no addressable rows", not panic: the panic is
// what surfaced as `SettingsForms: runtime error: invalid memory address or nil
// pointer dereference` five times per `--profile sdk` start.
func TestEntriesWithoutALoaderServiceIsEmpty(t *testing.T) {
	ctx := cordis.Root()
	editor := &ConfigEditor{ctx: ctx}
	defer func() {
		if r := recover(); r != nil {
			t.Fatalf("Entries() panicked without a loader service: %v", r)
		}
	}()
	entries := editor.Entries()
	if len(entries) != 0 {
		t.Fatalf("entries = %d; want 0 without a loader service", len(entries))
	}
}
