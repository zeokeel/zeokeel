// Package v4events holds Go-only typed models of every DSH Session format v4
// persisted record: the logical SessionHeader, the JSONL header line, and the
// 65 event types of DSH's docs/persistence-schema.json (formatVersion 2).
//
// DSH has no such package: the TypeScript types live in packages/core/session
// and in each owning plugin (SessionEventMap augmentations), and DSH generates
// docs/persistence-schema.json from them. The Go types here are generated from
// that schema (schema_gen.go, regenerate with
// `ZK_UPDATE_SCHEMA=1 go test ./packages/session/session-format/v4events -run TestSchemaGenFresh`).
//
// Byte compatibility: the durable codec path (packages/session/session-format*)
// works on the order-preserving sf.Object model. These structs are for typed
// reading and construction; their JSON member order is alphabetical (the
// schema does not record declaration order), so writers that need DSH's exact
// bytes must go through sf.Object. See ../PARITY.md.
package v4events
