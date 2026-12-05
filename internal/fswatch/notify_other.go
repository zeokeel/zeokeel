//go:build !linux

package fswatch

// newNotifier reports no native notifier: the watcher polls.
func newNotifier() notifier { return nil }
