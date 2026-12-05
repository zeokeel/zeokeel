// Port of DSH packages/experimental/liveshare/src/read-budgets.ts.
//
// Read budgets shared by the owner host and the served viewer page. One viewer
// read travels owner host → Relay → page, and each hop may hold it for its own
// bounded time; the numbers form one ordering the host must not invert.

package liveshare

import "time"

// StreamPollHold is the longest wait one `stream-next` poll holds before it
// reports a retryable wait.
const StreamPollHold = 10 * time.Second

// StreamBatchMax is the most stream values one `stream-next` answer carries.
const StreamBatchMax = 64

// StreamBatchWindow is how long one `stream-next` answer waits for a value
// already queued behind its first one.
const StreamBatchWindow = 4 * time.Millisecond

// StreamPollSlack is the slack a held poll may spend beyond its own hold before
// the host calls itself the slow hop.
const StreamPollSlack = 2 * time.Second

// ViewerReadTimeout is the per-read budget of the viewer page.
const ViewerReadTimeout = 25 * time.Second
