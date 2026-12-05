// Port of DSH packages/util/deque/src/index.ts.
//
// Zero-dependency circular deque for queues that retain entries across
// asynchronous work.

package deque

const minCapacity = 16

// Deque is a circular deque with amortized constant-time insertion and
// removal. Removed entries are cleared immediately, and sparse storage shrinks
// after the live entry count reaches one quarter of its capacity. The zero
// value is ready to use. It is not safe for concurrent use.
type Deque[T any] struct {
	buffer []T
	head   int
	count  int
}

// New returns an empty deque (equivalent to the zero value).
func New[T any]() *Deque[T] {
	return &Deque[T]{buffer: make([]T, minCapacity)}
}

// Size is the number of entries available to remove.
func (d *Deque[T]) Size() int { return d.count }

// PushBack appends one entry after the current tail.
func (d *Deque[T]) PushBack(value T) {
	d.ensureCapacity()
	tail := d.head + d.count
	if tail >= len(d.buffer) {
		tail -= len(d.buffer)
	}
	d.buffer[tail] = value
	d.count++
}

// PushFront inserts one entry before the current head.
func (d *Deque[T]) PushFront(value T) {
	d.ensureCapacity()
	if d.head == 0 {
		d.head = len(d.buffer) - 1
	} else {
		d.head--
	}
	d.buffer[d.head] = value
	d.count++
}

// PopFront removes the current head entry and clears its retained reference.
// ok is false when the deque is empty (DSH returns `undefined`; callers use
// Size to distinguish).
func (d *Deque[T]) PopFront() (value T, ok bool) {
	if d.count == 0 {
		return value, false
	}
	var zero T
	value = d.buffer[d.head]
	d.buffer[d.head] = zero
	d.head++
	if d.head == len(d.buffer) {
		d.head = 0
	}
	d.count--
	d.compact()
	return value, true
}

// Clear drops every entry and releases the current backing storage.
func (d *Deque[T]) Clear() {
	d.buffer = make([]T, minCapacity)
	d.head = 0
	d.count = 0
}

func (d *Deque[T]) ensureCapacity() {
	if d.buffer == nil {
		d.buffer = make([]T, minCapacity)
	}
	if d.count < len(d.buffer) {
		return
	}
	d.resize(len(d.buffer) * 2)
}

func (d *Deque[T]) compact() {
	if d.count == 0 {
		d.head = 0
		return
	}
	if len(d.buffer) > minCapacity && d.count <= len(d.buffer)/4 {
		d.resize(max(minCapacity, len(d.buffer)/2))
	}
}

func (d *Deque[T]) resize(capacity int) {
	next := make([]T, capacity)
	source := d.head
	for index := range d.count {
		next[index] = d.buffer[source]
		source++
		if source == len(d.buffer) {
			source = 0
		}
	}
	d.buffer = next
	d.head = 0
}
