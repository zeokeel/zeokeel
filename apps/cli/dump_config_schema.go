// Port of DSH apps/cli/src/dump-config-schema.ts: the schema-dump entry that
// inspects the composed profile without applying its plugins.
//
// The document prints on stdout, every diagnostic on stderr in DSH's
// `dsh: <level>:<location> <message>` form, and an incomplete document exits 1.

package cli

import (
	"fmt"
	"io"
	"path/filepath"

	"github.com/zeokeel/zeokeel/internal/registry"
	appboot "github.com/zeokeel/zeokeel/packages/boot/app-boot"
	"github.com/zeokeel/zeokeel/packages/session/session-format"
	"github.com/zeokeel/zeokeel/third_party/group"
	"github.com/zeokeel/zeokeel/third_party/include"
)

// configSchemaBuiltins resolves the `cordis:` rows the schema dump understands
// (DSH's loader builtins).
func configSchemaBuiltins(name string) (registry.Factory, bool) {
	switch name {
	case "group":
		return group.New, true
	case "include":
		return include.New, true
	}
	return nil, false
}

// runDumpConfigSchema prints one JSON Schema document and returns the process
// exit code: 1 when collection or projection was incomplete.
func runDumpConfigSchema(profileName string, patches []string, fromDefaultProfile, home string, stdout, stderr io.Writer) int {
	profile, err := prepareProfile(profileName, home, fromDefaultProfile, true, stderr)
	if err != nil {
		fmt.Fprintln(stderr, err.Error())
		return 1
	}
	layers, err := collectConfigDumpLayers(profile, home, false, patches)
	if err != nil {
		fmt.Fprintln(stderr, err.Error())
		return 1
	}
	layerPatches := make([][]include.PatchOptions, len(layers))
	for index, layer := range layers {
		layerPatches[index] = layer.Patches
	}
	document, diagnostics, complete, err := appboot.GenerateConfigSchemaDocument(
		profile, layerPatches, appboot.ConfigSchemaOptions{Lookup: Lookup, Builtins: configSchemaBuiltins})
	if err != nil {
		fmt.Fprintln(stderr, err.Error())
		return 1
	}
	encoded, err := sessionformat.MarshalIndentJS(document, "  ")
	if err != nil {
		fmt.Fprintln(stderr, err.Error())
		return 1
	}
	stdout.Write(encoded)
	io.WriteString(stdout, "\n")
	for _, diagnostic := range diagnostics {
		location := ""
		if diagnostic.HasPath {
			location = " [" + diagnostic.Path + "]"
		}
		fmt.Fprintf(stderr, "%s: %s:%s %s\n", Name, diagnostic.Level, location, diagnostic.Message)
	}
	// The root configuration is rewritten on every dump; the schema dump runs
	// over the same prepared profile as --dump-config.
	_ = filepath.Join(profile.Dir, profileRootFilename)
	if !complete {
		return 1
	}
	return 0
}
