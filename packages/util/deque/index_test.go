// Port of DSH packages/util/deque/tests/deque.spec.ts.

package deque

import (
	"slices"
	"testing"
)

func pop[T any](t *testing.T, d *Deque[T]) T {
	t.Helper()
	value, ok := d.PopFront()
	if !ok {
		t.Fatal("deque empty")
	}
	return value
}

func TestRemovesTailAppendedEntriesInFIFOOrder(t *testing.T) {
	d := New[int]()
	if d.Size() != 0 {
		t.Fatal("not empty")
	}
	if _, ok := d.PopFront(); ok {
		t.Fatal("popped from empty")
	}
	d.PushBack(1)
	d.PushBack(2)
	if d.Size() != 2 || pop(t, d) != 1 || pop(t, d) != 2 || d.Size() != 0 {
		t.Fatal("FIFO order broken")
	}
}

func TestPrependsEntriesBeforeTheExistingHead(t *testing.T) {
	var d Deque[int] // zero value is usable
	d.PushBack(3)
	d.PushFront(2)
	d.PushFront(1)
	if got := []int{pop(t, &d), pop(t, &d), pop(t, &d)}; !slices.Equal(got, []int{1, 2, 3}) {
		t.Fatalf("got %v", got)
	}
}

func TestAppendsThroughTheArrayBoundaryWithoutGrowing(t *testing.T) {
	d := New[int]()
	for value := range 8 {
		d.PushBack(value)
	}
	for value := range 6 {
		if pop(t, d) != value {
			t.Fatal("order")
		}
	}
	for value := 8; value <= 16; value++ {
		d.PushBack(value)
	}
	for value := 6; value <= 16; value++ {
		if got := pop(t, d); got != value {
			t.Fatalf("got %d want %d", got, value)
		}
	}
}

func TestPreservesOrderAcrossWrappingGrowthAndSparseCompaction(t *testing.T) {
	d := New[int]()
	for value := range 32 {
		d.PushBack(value)
	}
	for value := range 24 {
		if pop(t, d) != value {
			t.Fatal("order")
		}
	}
	if len(d.buffer) != 16 {
		t.Fatalf("capacity %d", len(d.buffer))
	}
	for value := 32; value < 128; value++ {
		d.PushBack(value)
	}
	for value := 24; value < 128; value++ {
		if pop(t, d) != value {
			t.Fatal("order")
		}
	}
	if d.Size() != 0 || len(d.buffer) != 16 {
		t.Fatalf("size %d capacity %d", d.Size(), len(d.buffer))
	}
}

func TestReleasesARemovedReferenceBeforeSparseCompaction(t *testing.T) {
	d := New[*int]()
	removed := new(int)
	d.PushBack(removed)
	d.PushBack(new(int))
	if pop(t, d) != removed {
		t.Fatal("wrong entry")
	}
	if slices.Contains(d.buffer, removed) || len(d.buffer) != 16 {
		t.Fatal("removed reference retained")
	}
}

func TestDropsRetainedStorageAndRemainsReusableAfterClear(t *testing.T) {
	d := New[*int]()
	retained := new(int)
	d.PushBack(retained)
	for index := 1; index < 64; index++ {
		d.PushBack(&index)
	}
	grown := d.buffer
	d.Clear()
	if d.Size() != 0 {
		t.Fatal("not cleared")
	}
	if _, ok := d.PopFront(); ok {
		t.Fatal("popped after clear")
	}
	if &d.buffer[0] == &grown[0] || slices.Contains(d.buffer, retained) || len(d.buffer) != 16 {
		t.Fatal("storage retained")
	}
	value := new(int)
	d.PushBack(value)
	if pop(t, d) != value {
		t.Fatal("not reusable")
	}
}

func TestUsesSizeToDistinguishAZeroEntryFromAnEmptyDeque(t *testing.T) {
	d := New[*int]()
	d.PushBack(nil)
	if d.Size() != 1 {
		t.Fatal("size")
	}
	d.PopFront()
	if d.Size() != 0 {
		t.Fatal("size")
	}
}
