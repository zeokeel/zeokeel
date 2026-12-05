// Port of DSH packages/compaction/compaction/src/brand.ts.

package compaction

// CompactionId is the stable identity shared by one compact
// start/summary/checkpoint/end transaction.
type CompactionId string
