// Go-only: process-wide lookup and Context wire declarations, standing in
// for DSH's TypeScript declaration merges (TypertLookupMap, TypertContextMap)
// that a generator turns into each descriptor's wire fields. Hand-written Go
// Remote methods name a lookup or Context key; its declaration supplies the
// wire field, like a type declaration shared by every registry.

package registry

import (
	"fmt"
	"regexp"
	"sync"

	"github.com/zeokeel/zeokeel/packages/typert/protocol"
)

// ContextDefinition is a stable scoped-Context wire declaration.
type ContextDefinition struct {
	Key            string
	Wire           string
	WireTypeSymbol string
}

var (
	declarationsMu sync.Mutex
	lookupDefs     = map[string]protocol.LookupDefinition{}
	contextDefs    = map[string]ContextDefinition{}
	identPattern   = regexp.MustCompile(`^[A-Za-z_$][A-Za-z0-9_$]*$`)
)

// DeclareLookup declares one lookup's stable wire field. Parameter defaults
// to Key; redeclaring the same definition is a no-op.
func DeclareLookup(definition protocol.LookupDefinition) error {
	if definition.Key == "" || !identPattern.MatchString(definition.Wire) {
		return fmt.Errorf("typert: invalid lookup wire field %q", definition.Wire)
	}
	if definition.Parameter == "" {
		definition.Parameter = definition.Key
	}
	declarationsMu.Lock()
	defer declarationsMu.Unlock()
	if existing, ok := lookupDefs[definition.Key]; ok && existing != definition {
		return fmt.Errorf("typert: lookup %q changed its wire declaration during this registry lifetime", definition.Key)
	}
	lookupDefs[definition.Key] = definition
	return nil
}

// DeclareContext declares one scoped Context's stable wire field.
func DeclareContext(definition ContextDefinition) error {
	if definition.Key == "" || !identPattern.MatchString(definition.Wire) {
		return fmt.Errorf("typert: invalid Context wire field %q", definition.Wire)
	}
	declarationsMu.Lock()
	defer declarationsMu.Unlock()
	if existing, ok := contextDefs[definition.Key]; ok && existing != definition {
		return fmt.Errorf("typert: Context %q changed its wire declaration during this registry lifetime", definition.Key)
	}
	contextDefs[definition.Key] = definition
	return nil
}

// LookupDeclaration returns the declaration of key.
func LookupDeclaration(key string) (protocol.LookupDefinition, bool) {
	declarationsMu.Lock()
	defer declarationsMu.Unlock()
	definition, ok := lookupDefs[key]
	return definition, ok
}

// ContextDeclaration returns the declaration of key.
func ContextDeclaration(key string) (ContextDefinition, bool) {
	declarationsMu.Lock()
	defer declarationsMu.Unlock()
	definition, ok := contextDefs[key]
	return definition, ok
}
