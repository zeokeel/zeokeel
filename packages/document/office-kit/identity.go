// Port of DSH packages/document/office-kit/src/identity.ts.

package officekit

// OfficeSourceKey is the authorized execution scope and canonical source
// path, encoded by the consumer.
type OfficeSourceKey string

// OfficeKitGeneration is one provider lifetime, including its engine,
// rendering settings, and font configuration.
type OfficeKitGeneration string

// OfficeKitKey is the provider generation and source-content digest;
// consumers must not parse it.
type OfficeKitKey string
