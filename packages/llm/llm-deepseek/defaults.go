// Port of DSH packages/llm/llm-deepseek/src/defaults.ts.
//
// Shared provider limits and Chat Files API defaults.

package llmdeepseek

const (
	// MaxImageBytes is the provider hard encoded-byte limit for one request image.
	MaxImageBytes = 32 * 1024 * 1024
	// DefaultStreamIdleTimeoutMs is the default maximum idle interval while an adapter stream read is outstanding.
	DefaultStreamIdleTimeoutMs = 300_000
	// DefaultContextWindow is the default combined request/response context capacity.
	DefaultContextWindow = 1_000_000
	// DefaultMaxTokens is the default per-request output-token cap.
	DefaultMaxTokens = 256_000
	// DefaultMaxInlineRequestImageBytes bounds accumulated base64 image payload after Files API fallback.
	DefaultMaxInlineRequestImageBytes = 20 * 1024 * 1024
	// DefaultImageOffloadByteQuantum is the deterministic raw-byte removal step.
	DefaultImageOffloadByteQuantum = 64 * 1024 * 1024
	// DefaultInlineImageOffloadByteQuantum is the deterministic base64-byte removal step after Files API fallback.
	DefaultInlineImageOffloadByteQuantum = 10 * 1024 * 1024
	// DefaultImageOffloadCountQuantum is the deterministic image-count removal step.
	DefaultImageOffloadCountQuantum = 20
	// DefaultFileExpirySeconds is the default explicit lifetime for uploaded images.
	DefaultFileExpirySeconds = 7 * 24 * 60 * 60
	// DefaultFileRefreshMarginSeconds is the default proactive refresh window for indexed file ids.
	DefaultFileRefreshMarginSeconds = 60 * 60
	// DefaultFileQuotaCleanupBatch is the default number of oldest harness-owned files removed on quota recovery.
	DefaultFileQuotaCleanupBatch = 100
	// MaxFileUploadConcurrency is the maximum simultaneous Files uploads per model request.
	MaxFileUploadConcurrency = 3
	// MaxFileUploadRetries is the maximum additional upload attempts per image.
	MaxFileUploadRetries = 2
	// DefaultFileUploadRetryDelayMs is the local wait after an upload is rate limited.
	DefaultFileUploadRetryDelayMs = 500
	// DefaultFilesAPITimeoutMs is the default deadline for resolving one request image through the Files API.
	DefaultFilesAPITimeoutMs = 20_000
)
