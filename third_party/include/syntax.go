// Port of the source-position half of vendor/include/src/index.ts
// (@deepseek-ai/cordis-plugin-include): `parseSyntax`, `seek`, `findEntry`,
// `Include._locate` and `Include.getLocation`.
//
// DSH keeps the parsed YAML document of the file it read so that a diagnostic
// can name the line and column that writes a value; a JSON file is read as YAML
// for that purpose too (JSON is a YAML subset), so one code path serves both.
package include

import (
	"fmt"

	"github.com/zeokeel/zeokeel/third_party/loader"
	"gopkg.in/yaml.v3"
)

// syntax is a parsed config file kept for source positions (DSH `Syntax`).
type syntax struct {
	document *yaml.Node
}

// parseSyntax parses content for positions only. Parse errors are ignored here:
// the caller has already rejected the file, and a half-parsed document still
// locates what it did parse (DSH `parseSyntax` with `prettyErrors: false`).
func parseSyntax(content string) *syntax {
	var doc yaml.Node
	_ = yaml.Unmarshal([]byte(content), &doc)
	if doc.Kind == 0 || len(doc.Content) == 0 {
		return &syntax{}
	}
	return &syntax{document: doc.Content[0]}
}

// position is a one-based source position inside the parsed file.
type position struct {
	line   int
	column int
}

// locate returns the position of node.
func locate(node *yaml.Node) (position, bool) {
	if node == nil || node.Line <= 0 {
		return position{}, false
	}
	return position{line: node.Line, column: node.Column}, true
}

// resolveAlias follows an alias node to the node it anchors.
func resolveAlias(node *yaml.Node) *yaml.Node {
	for node != nil && node.Kind == yaml.AliasNode {
		node = node.Alias
	}
	return node
}

// descend returns the value node a path key selects and the node that represents
// it in the source: a collection is represented by the key that holds it, a
// sequence item by the item (DSH `seek`).
func descend(node *yaml.Node, key any) (*yaml.Node, *yaml.Node) {
	node = resolveAlias(node)
	if node == nil {
		return nil, nil
	}
	switch node.Kind {
	case yaml.MappingNode:
		want := fmt.Sprint(key)
		for i := 0; i+1 < len(node.Content); i += 2 {
			entryKey, entryValue := node.Content[i], node.Content[i+1]
			if resolveAlias(entryKey).Value == want {
				return entryValue, entryKey
			}
		}
	case yaml.SequenceNode:
		index, ok := toIndex(key)
		if !ok || index < 0 || index >= len(node.Content) {
			return nil, nil
		}
		item := node.Content[index]
		return item, item
	}
	return nil, nil
}

// toIndex reads a path element as a sequence index (JS `items[key]`).
func toIndex(key any) (int, bool) {
	switch v := key.(type) {
	case int:
		return v, true
	case int64:
		return int(v), true
	case float64:
		return int(v), float64(int(v)) == v
	case string:
		var out int
		if _, err := fmt.Sscan(v, &out); err != nil {
			return 0, false
		}
		return out, true
	}
	return 0, false
}

// seek returns the position of the node at path, or of its deepest ancestor. A
// collection is represented by the key that holds it (DSH `seek`).
func (s *syntax) seek(path []any) (position, bool) {
	if s == nil || s.document == nil {
		return position{}, false
	}
	node := s.document
	anchor, ok := locate(node)
	if !ok {
		return position{}, false
	}
	for _, key := range path {
		value, holder := descend(node, key)
		if value == nil {
			break
		}
		node = value
		if pos, ok := locate(holder); ok {
			anchor = pos
		}
	}
	if node = resolveAlias(node); node != nil && node.Kind == yaml.ScalarNode {
		if pos, ok := locate(node); ok {
			return pos, true
		}
	}
	return anchor, true
}

// findEntry is the index path of an entry in a nested entry list (DSH
// `findEntry`): `[0]`, or `[1, "config", 2]` for a nested group member.
func findEntry(entries []any, id string) []any {
	for index, item := range entries {
		options, ok := loader.ToEntryOptions(item)
		if !ok {
			continue
		}
		if options.ID() == id {
			return []any{index}
		}
		if !options.IsGroup() {
			continue
		}
		children, ok := loader.AsSlice(options["config"])
		if !ok {
			continue
		}
		if path := findEntry(children, id); path != nil {
			return append([]any{index, "config"}, path...)
		}
	}
	return nil
}

// GetLocation is where a value of the tree-local entry id is written: the file
// itself, a patch that overrides the key, or the patch the entry is inserted in
// (DSH `Include.getLocation`). A value changed at runtime is not written
// anywhere yet, so it has no position.
func (i *Include) GetLocation(id string, path []any) *loader.SourceLocation {
	i.mu.Lock()
	cache, index, journal, filename := i.cache, i.index, i.journal, i.Filename
	i.mu.Unlock()
	if cache == nil || index == nil {
		return nil
	}
	record := journal[id]
	if record != nil && record.Kind == JournalRemove {
		return nil
	}
	if len(path) > 0 && record != nil {
		if _, changed := record.Changes[fmt.Sprint(path[0])]; changed {
			return nil
		}
	}

	owner := index.Entry(id)
	if len(path) > 0 {
		owner = index.Key(id, fmt.Sprint(path[0]))
	}
	switch owner.Type {
	case OwnerPatch:
		return i.entryLocation(append([]any{"config", "patches", owner.Index}, path...))
	case OwnerEmbedded:
		prefix := i.embeddedPrefix(owner, id)
		if prefix == nil {
			return nil
		}
		target := append([]any{"config", "patches", owner.Index, owner.Key}, prefix...)
		return i.entryLocation(append(target, path...))
	}
	if i.entry == nil {
		return nil
	}
	prefix := findEntry(cache.data, id)
	if prefix == nil {
		return nil
	}
	pos, ok := cache.syntax.seek(append(prefix, path...))
	if !ok {
		return nil
	}
	return &loader.SourceLocation{Filename: filename, Line: pos.line, Column: pos.column}
}

// entryLocation resolves a path inside the Include entry's own options through
// the parent tree, which may be another file.
func (i *Include) entryLocation(path []any) *loader.SourceLocation {
	if i.entry == nil {
		return nil
	}
	return i.entry.GetLocation(path)
}

// embeddedPrefix is the index path of an entry written in a patch list
// (DSH `findEntry(this.config.patches![owner.index][owner.key], id)`).
func (i *Include) embeddedPrefix(owner EntryOwner, id string) []any {
	i.mu.Lock()
	patches := i.config.Patches
	i.mu.Unlock()
	if owner.Index < 0 || owner.Index >= len(patches) {
		return nil
	}
	list, ok := loader.AsSlice(patches[owner.Index][owner.Key])
	if !ok {
		return nil
	}
	return findEntry(list, id)
}
