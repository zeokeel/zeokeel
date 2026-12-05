// Port of DSH packages/storage/storage-domain/src/events.ts.
//
// Change-event vocabulary of the domain data form. Every durable write emits
// one `domain/changed` event after the backend resolves durability, carrying
// the new snapshot and an operation discriminant — never the old value.

package storagedomain

// EventChanged is the Cordis event name, emitted once per write strictly
// after the backend acknowledged durability; events of one domain arrive in
// its write-chain order. The single argument is a DomainChanged.
const EventChanged = "domain/changed"

// Operations (DomainChanged.Operation).
const (
	OperationPut     = "put"
	OperationDeleted = "deleted"
)

// DomainChanged is one durable domain change; switch on Operation.
type DomainChanged struct {
	// Domain is the owning domain name.
	Domain string `json:"domain"`
	// Table is the table name; "" for a global-singleton write.
	Table string `json:"table"`
	// Key is the record key; "" for a global-singleton write.
	Key string `json:"key"`
	// Operation is `put` or `deleted`.
	Operation string `json:"operation"`
	// Value is the new snapshot on `put`; nil for tombstones.
	Value any `json:"value,omitempty"`
}
