package appboot

import (
	"io/fs"
	"testing"

	"github.com/zeokeel/zeokeel/frontend"
)

// TestShippedOptionalBundleMetadataReadsFromTheInstallation proves an
// optional bundle the installation ships (switched off, not installed in the
// profile) still resolves its display metadata: the plugin manager lists it
// with its localized title and description, as DSH reads them from the
// installation's node_modules.
func TestShippedOptionalBundleMetadataReadsFromTheInstallation(t *testing.T) {
	const name = "@deepseek-ai/dsh-timeline"
	if _, err := fs.Stat(frontend.FS, "dist/bundles/"+name+"/locale/en.json"); err != nil {
		t.Skipf("frontend artifacts are not built (make frontend): %v", err)
	}
	meta := NewPluginPackages(t.TempDir(), ProfileOptions{}).MetaOf(name, "")
	if meta == nil || meta.Error != "" || meta.Title == nil || meta.Description == nil {
		t.Fatalf("meta = %+v", meta)
	}
	t.Logf("title=%+v", *meta.Title)
}
