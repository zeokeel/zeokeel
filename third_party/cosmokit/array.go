// Port of DSH vendor/cosmokit/src/array.ts.

package cosmokit

import "slices"

// Contain reports whether every item of array2 is present in array1.
func Contain[T comparable](array1, array2 []T) bool {
	for _, item := range array2 {
		if !slices.Contains(array1, item) {
			return false
		}
	}
	return true
}

// Intersection returns the items of array1 that also appear in array2.
func Intersection[T comparable](array1, array2 []T) []T {
	result := []T{}
	for _, item := range array1 {
		if slices.Contains(array2, item) {
			result = append(result, item)
		}
	}
	return result
}

// Difference returns the items of array1 that do not appear in array2.
func Difference[T comparable](array1, array2 []T) []T {
	result := []T{}
	for _, item := range array1 {
		if !slices.Contains(array2, item) {
			result = append(result, item)
		}
	}
	return result
}

// Union returns the set-union of both arrays in first-occurrence order.
func Union[T comparable](array1, array2 []T) []T {
	return Deduplicate(append(append([]T{}, array1...), array2...))
}

// Deduplicate removes duplicates, keeping first-occurrence order.
func Deduplicate[T comparable](array []T) []T {
	seen := make(map[T]bool, len(array))
	result := []T{}
	for _, item := range array {
		if !seen[item] {
			seen[item] = true
			result = append(result, item)
		}
	}
	return result
}

// Remove deletes the first occurrence of item from *list and reports whether
// it was found.
func Remove[T comparable](list *[]T, item T) bool {
	if list == nil {
		return false
	}
	index := slices.Index(*list, item)
	if index < 0 {
		return false
	}
	*list = slices.Delete(*list, index, index+1)
	return true
}

// MakeArray normalizes nullish, scalar or array input to an array: nil → [],
// a []any is returned as is, anything else is wrapped.
func MakeArray(source any) []any {
	switch value := source.(type) {
	case nil:
		return []any{}
	case []any:
		return value
	default:
		return []any{value}
	}
}
