// Port of DSH packages/attachment/attachment-local/src/compression-limiter.ts.

package attachmentlocal

// CompressionLimiter bounds simultaneous image transformations per store.
type CompressionLimiter struct {
	slots chan struct{}
}

// NewCompressionLimiter returns a limiter with concurrency slots.
func NewCompressionLimiter(concurrency int) *CompressionLimiter {
	return &CompressionLimiter{slots: make(chan struct{}, concurrency)}
}

// Concurrency is the configured slot count.
func (l *CompressionLimiter) Concurrency() int { return cap(l.slots) }

// Run runs task after a slot becomes available.
func Run[T any](l *CompressionLimiter, task func() (T, error)) (T, error) {
	l.slots <- struct{}{}
	defer func() { <-l.slots }()
	return task()
}
