// The subset of the `mime@4` package DSH's resolveDragFileName calls
// (getExtension / getAllExtensions on the default instance built from the
// standard and other type tables, in that order).

package filedrag

import "strings"

type mimeTypeEntry struct {
	Type       string
	Extensions []string
}

var (
	typeToExtension  = map[string]string{}
	typeToExtensions = map[string]map[string]bool{}
)

func init() {
	// new Mime(standardTypes, otherTypes): define() each table in order.
	for _, table := range [][]mimeTypeEntry{standardTypes, otherTypes} {
		for _, entry := range table {
			typ := strings.ToLower(entry.Type)
			all := typeToExtensions[typ]
			if all == nil {
				all = map[string]bool{}
				typeToExtensions[typ] = all
			}
			for index, extension := range entry.Extensions {
				extension = strings.TrimPrefix(strings.ToLower(extension), "*")
				all[extension] = true
				if index == 0 {
					typeToExtension[typ] = extension
				}
			}
		}
	}
}

// mimeGetExtension is `mime.getExtension(type)`. present mirrors JS's
// `null`: an empty type yields ("", true) because mime returns the falsy
// type itself rather than null.
func mimeGetExtension(typ string) (extension string, present bool) {
	typ, _, _ = strings.Cut(typ, ";")
	if typ == "" {
		return "", true
	}
	extension, present = typeToExtension[strings.ToLower(strings.TrimSpace(typ))]
	return extension, present
}

// mimeGetAllExtensions is `mime.getAllExtensions(type)`; nil for unknown types.
func mimeGetAllExtensions(typ string) map[string]bool {
	typ, _, _ = strings.Cut(typ, ";")
	return typeToExtensions[strings.ToLower(strings.TrimSpace(typ))]
}
