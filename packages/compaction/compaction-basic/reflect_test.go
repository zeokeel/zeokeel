package compactionbasic

import "reflect"

// reflectDeepEqual is the deep-equality helper the test fixtures share.
func reflectDeepEqual(a, b any) bool { return reflect.DeepEqual(a, b) }
