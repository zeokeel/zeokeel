// Port of DSH packages/experimental/inspector/src/shared/cordis/object-registry.ts.
//
// Realm-local retention and identity for live objects referenced by Inspector
// snapshots. The strong-reference tables live in `cordis_collector.go`; this
// file owns the JavaScript-side identity expression and the identification
// function the Host realm sends through CDP.
//
// In DSH `identifyRealmObject` runs inside the inspected JavaScript realm. The
// Go host has no JavaScript realm of its own, so only the expression builder is
// used; Client realms run the same registry code in the browser bundle
// (PARITY 未移植 C 类: Host V8 域无对象).

package inspector

// RealmObjectRegistrySymbol is the global symbol key shared by every inspector
// collector in one realm.
const RealmObjectRegistrySymbol = "dsh.inspector.realm-object-registries"

// MaxFiberWrapperDepth bounds thenable-facade unwrapping during
// identification.
const MaxFiberWrapperDepth = 8

// IdentifyRealmObjectFunction is the self-contained function DSH sends through
// CDP to identify its `this` object in the inspected realm.
var IdentifyRealmObjectFunction = `function () {
  const table = globalThis[Symbol.for(` + quoteJSONString(RealmObjectRegistrySymbol) + `)]
  if (!(table instanceof Map)) return undefined
  for (const registry of table.values()) {
    const reference = registry.identify(this)
    if (reference !== undefined) return reference
  }
  return undefined
}`

// RealmObjectExpression builds an expression that resolves one reference inside
// its owning realm.
func RealmObjectExpression(reference InspectorObjectReference) string {
	return "globalThis[Symbol.for(" + quoteJSONString(RealmObjectRegistrySymbol) + ")]?.get(" +
		quoteJSONString(reference.RegistryID) + ")?.resolve(" + quoteJSONString(reference.Handle) + ")"
}
