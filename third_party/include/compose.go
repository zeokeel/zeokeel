// Go-only layering helpers. They mirror the DSH profile composer around
// Include, which lives outside vendor/include:
//   - ParsePatchList / ReadPatchFile: packages/boot/app-boot/src/index.ts
//     `parsePatchList`, `loadOverlayPatches`, `loadOptionalPatches`
//     (without the binName prefix and inserted-path anchoring, which stay
//     with the app-boot port);
//   - ComposeEntries: packages/boot/app-boot/src/profile.ts `composeEntries`
//     (one `applyEntryPatches([], layers.flat())` call over an empty root).
package include

import (
	"errors"
	"fmt"
	"io/fs"
	"os"

	"github.com/zeokeel/zeokeel/third_party/loader"
)

// ParsePatchList parses a patch-list document (a bundle `cordis.patch.yml`, a
// profile patch or a `--patch` overlay): a top-level YAML array of mappings.
func ParsePatchList(file, content string) ([]PatchOptions, error) {
	parsed, err := ParseEntryYAML(content)
	if err != nil {
		return nil, fmt.Errorf("failed to parse patches %s: %w", file, err)
	}
	list, ok := parsed.([]any)
	if !ok {
		return nil, fmt.Errorf("patches %s must be a top-level YAML array of loader patch entries", file)
	}
	// Patch rows become the Go map carrier the loader mutates (a leaf entry's
	// `config` keeps its ordered object); an `insert` list is an entry list and
	// is normalized in turn, so overrides reach the mounted entry itself.
	list = NormalizeEntryRows(list)
	out := make([]PatchOptions, len(list))
	for index, entry := range list {
		m, ok := loader.AsMap(entry)
		if !ok {
			return nil, fmt.Errorf("patches entry %d in %s must be a mapping (a loader patch entry)", index+1, file)
		}
		out[index] = PatchOptions(m)
	}
	return out, nil
}

// ReadPatchFile reads a required patch-list file.
func ReadPatchFile(file string) ([]PatchOptions, error) {
	content, err := os.ReadFile(file)
	if err != nil {
		return nil, fmt.Errorf("failed to read overlay %s: %w", file, err)
	}
	return ParsePatchList(file, string(content))
}

// ReadOptionalPatchFile reads an optional patch-list file; a missing file is
// (nil, nil): "no layer".
func ReadOptionalPatchFile(file string) ([]PatchOptions, error) {
	content, err := os.ReadFile(file)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("failed to read patches %s: %w", file, err)
	}
	return ParsePatchList(file, string(content))
}

// ComposeEntries composes patch layers (bundle base → bundle web-app →
// profile patch → home patch → --patch files) into the effective entry list
// over an empty root. The layers are cloned first; warn receives rendered
// skipped-patch diagnostics (nil is silent).
func ComposeEntries(layers [][]PatchOptions, warn func(message string)) []loader.EntryOptions {
	var flat []PatchOptions
	for _, layer := range layers {
		for _, patch := range layer {
			flat = append(flat, PatchOptions(loader.Clone(map[string]any(patch)).(map[string]any)))
		}
	}
	return ApplyPatches(nil, flat, func(format string, args ...any) {
		if warn != nil {
			warn(FormatWarn(format, args...))
		}
	}).Data
}

// FlattenLayers concatenates layers in application order (the patch list a
// root Include receives as `patches`).
func FlattenLayers(layers [][]PatchOptions) []PatchOptions {
	var flat []PatchOptions
	for _, layer := range layers {
		flat = append(flat, layer...)
	}
	return flat
}
