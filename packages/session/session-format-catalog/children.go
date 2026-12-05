// Port of DSH packages/session/session-format-catalog/src/children.ts.

package sessionformatcatalog

import (
	sf "github.com/zeokeel/zeokeel/packages/session/session-format"
	v3 "github.com/zeokeel/zeokeel/packages/session/session-format-v3-to-v4"
)

// CreateSessionFormatCatalogWithChildren assembles a catalog whose V3→V4 edge
// knows one parent's historical children. children is complete child evidence
// retained unchanged for the catalog's lifetime; an empty slice declares no
// children.
func CreateSessionFormatCatalogWithChildren(children []sf.Value) (sf.Catalog, error) {
	migration := v3.CreateSessionFormatV3ToV4(children)
	options := SessionFormatCatalogOptions
	options.Migrations = make([]*sf.Migration, len(SessionFormatCatalogOptions.Migrations))
	for i, edge := range SessionFormatCatalogOptions.Migrations {
		if edge == v3.SessionFormatV3ToV4 {
			edge = migration
		}
		options.Migrations[i] = edge
	}
	return sf.CreateSessionFormatCatalog(options)
}
