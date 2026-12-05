// Port of DSH packages/storage/storage-domain/src/spec.ts.
//
// Domain declaration vocabulary. A spec is the single source of a domain's
// identity, layout, and record schemas: the owning package defines it once
// with DefineDomain and the runtime (validation, descriptor projection)
// derives from it. DSH record schemas are zod; Go record schemas implement
// Schema (JSONSchema decodes into a Go type), while plugin Config stays
// Schemastery.

package storagedomain

import (
	"encoding/json"
	"errors"
	"fmt"
	"reflect"

	"github.com/zeokeel/zeokeel/packages/storage/storage"
)

// Schema validates one stored JSON value at the durable boundary and returns
// the parsed record (zod `schema.parse`).
type Schema interface {
	Parse(raw json.RawMessage) (any, error)
}

// SchemaFunc adapts a function to Schema.
type SchemaFunc func(raw json.RawMessage) (any, error)

// Parse implements Schema.
func (f SchemaFunc) Parse(raw json.RawMessage) (any, error) { return f(raw) }

// JSONSchema decodes a stored value into T with encoding/json (unknown
// object keys are stripped, as zod objects do) and runs the optional
// validators. JSON null is rejected unless T is a pointer, map, slice or
// interface type. The parsed record is a T value.
func JSONSchema[T any](validators ...func(T) error) Schema {
	nullable := false
	switch reflect.TypeFor[T]().Kind() {
	case reflect.Pointer, reflect.Map, reflect.Slice, reflect.Interface:
		nullable = true
	}
	return SchemaFunc(func(raw json.RawMessage) (any, error) {
		if !nullable && (raw == nil || string(raw) == "null") {
			return nil, errors.New("expected value, received null")
		}
		var value T
		if err := json.Unmarshal(raw, &value); err != nil {
			return nil, err
		}
		for _, validate := range validators {
			if err := validate(value); err != nil {
				return nil, err
			}
		}
		return value, nil
	})
}

// GlobalSpec is the global singleton declaration: schema plus the value used
// before the first write.
type GlobalSpec struct {
	// Schema validates the stored global at the durable boundary.
	Schema Schema
	// Initial is served when the medium holds no global yet; not written
	// until the first Set.
	Initial any
}

// TableSpec is one table declaration.
type TableSpec struct {
	// Name must match storage.UnitNameRE.
	Name string
	// ValueSchema validates every stored record at the durable boundary.
	ValueSchema Schema
}

// InvalidRecordsBackupAndSkip is the only DomainSpec.InvalidRecords policy.
const InvalidRecordsBackupAndSkip = "backup-and-skip"

// DomainSpec is the static declaration of one domain: identity, version, and
// record layout.
type DomainSpec struct {
	// Name must match storage.UnitNameRE (doubles as the backend unit name).
	Name string
	// Version is the current domain format version.
	Version int
	// Layout is "" / `single` or `per-record` (see storage.KvUnitDescriptor).
	Layout string
	// CompatibleVersions are older versions whose stored records the current
	// record schemas also accept.
	CompatibleVersions []int
	// InvalidRecords is "" (reject the open with `invalid-record`) or
	// `backup-and-skip` (move the failing record aside, log, and continue).
	InvalidRecords string
	// Global is the optional global singleton slot.
	Global *GlobalSpec
	// Tables are the table declarations in declaration order.
	Tables []TableSpec
}

// DefineDomain validates a spec. Misconfiguration fails loud before any
// medium is touched: a domain or table name outside UnitNameRE, a version
// that is not a non-negative integer, an invalid layout or policy, or a
// global schema that accepts null (null is the medium's "never written"
// sentinel, so a stored null could not round-trip).
func DefineDomain(spec DomainSpec) (DomainSpec, error) {
	if !storage.UnitNameRE.MatchString(spec.Name) {
		return spec, fmt.Errorf("domain name '%s' must match %s", spec.Name, storage.UnitNameSource)
	}
	if spec.Version < 0 {
		return spec, fmt.Errorf("domain '%s' version must be a non-negative integer, got %d", spec.Name, spec.Version)
	}
	for _, compat := range spec.CompatibleVersions {
		if compat < 0 || compat >= spec.Version {
			return spec, fmt.Errorf("domain '%s' compatibleVersions entries must be non-negative integers below version %d, got %d", spec.Name, spec.Version, compat)
		}
	}
	if spec.Layout != "" && spec.Layout != storage.LayoutSingle && spec.Layout != storage.LayoutPerRecord {
		return spec, fmt.Errorf("domain '%s' layout must be 'single' or 'per-record', got %s", spec.Name, spec.Layout)
	}
	if spec.InvalidRecords != "" && spec.InvalidRecords != InvalidRecordsBackupAndSkip {
		return spec, fmt.Errorf("domain '%s' invalidRecords must be 'backup-and-skip' when present, got %s", spec.Name, spec.InvalidRecords)
	}
	for _, table := range spec.Tables {
		if !storage.UnitNameRE.MatchString(table.Name) {
			return spec, fmt.Errorf("domain '%s' table name '%s' must match %s", spec.Name, table.Name, storage.UnitNameSource)
		}
	}
	if spec.Global != nil {
		if _, err := spec.Global.Schema.Parse(json.RawMessage("null")); err == nil {
			return spec, fmt.Errorf("domain '%s' global schema must not accept null: "+
				`null is the medium's "never written" sentinel, so a stored null could not round-trip`, spec.Name)
		}
	}
	return spec, nil
}

// MustDefineDomain is DefineDomain for package-level declarations: it
// panics on misconfiguration (DSH throws at module load).
func MustDefineDomain(spec DomainSpec) DomainSpec {
	defined, err := DefineDomain(spec)
	if err != nil {
		panic(err)
	}
	return defined
}

// DescriptorOf projects a spec onto the backend-facing unit descriptor.
func DescriptorOf(spec DomainSpec) storage.KvUnitDescriptor {
	tables := make([]string, len(spec.Tables))
	for i, table := range spec.Tables {
		tables[i] = table.Name
	}
	return storage.KvUnitDescriptor{
		Name:               spec.Name,
		Version:            spec.Version,
		Tables:             tables,
		HasGlobal:          spec.Global != nil,
		Layout:             spec.Layout,
		CompatibleVersions: spec.CompatibleVersions,
	}
}
