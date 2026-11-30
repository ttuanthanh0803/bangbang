package pycompat

import (
	"iter"
	"maps"
	"slices"
)

// OrderedMap preserves key insertion order like Python's built-in dict.
// Updating an existing key replaces its value in place without changing its order;
// deleting and re-inserting appends the key at the end.
// Zero value is NOT ready for writes; construct with NewOrderedMap.
type OrderedMap[K comparable, V any] struct {
	index map[K]int
	keys  []K
	vals  []V
}

// NewOrderedMap creates an OrderedMap with an optional capacity hint.
func NewOrderedMap[K comparable, V any](capHint int) *OrderedMap[K, V] {
	if capHint < 0 {
		capHint = 0
	}
	return &OrderedMap[K, V]{
		index: make(map[K]int, capHint),
		keys:  make([]K, 0, capHint),
		vals:  make([]V, 0, capHint),
	}
}

// Len returns the number of entries in the map.
func (m *OrderedMap[K, V]) Len() int {
	if m == nil {
		return 0
	}
	return len(m.keys)
}

// Has reports whether key is present.
func (m *OrderedMap[K, V]) Has(key K) bool {
	if m == nil {
		return false
	}
	_, ok := m.index[key]
	return ok
}

// Get returns the value associated with key, if present.
func (m *OrderedMap[K, V]) Get(key K) (V, bool) {
	if m == nil {
		var zero V
		return zero, false
	}
	idx, ok := m.index[key]
	if !ok {
		var zero V
		return zero, false
	}
	return m.vals[idx], true
}

// Set inserts or updates key while preserving insertion order.
func (m *OrderedMap[K, V]) Set(key K, val V) {
	if idx, ok := m.index[key]; ok {
		m.vals[idx] = val
		return
	}
	m.index[key] = len(m.keys)
	m.keys = append(m.keys, key)
	m.vals = append(m.vals, val)
}

// Delete removes key if present and compacts the ordered slices to preserve remaining order.
func (m *OrderedMap[K, V]) Delete(key K) bool {
	if m == nil {
		return false
	}
	idx, ok := m.index[key]
	if !ok {
		return false
	}
	delete(m.index, key)
	m.keys = slices.Delete(m.keys, idx, idx+1)
	m.vals = slices.Delete(m.vals, idx, idx+1)
	for i := idx; i < len(m.keys); i++ {
		m.index[m.keys[i]] = i
	}
	return true
}

// Keys returns a copy of all keys in insertion order.
func (m *OrderedMap[K, V]) Keys() []K {
	if m == nil || len(m.keys) == 0 {
		return nil
	}
	return slices.Clone(m.keys)
}

// Values returns a copy of all values in insertion order.
func (m *OrderedMap[K, V]) Values() []V {
	if m == nil || len(m.vals) == 0 {
		return nil
	}
	return slices.Clone(m.vals)
}

// ValuesView returns the internal ordered value slice directly without cloning.
// Callers MUST NOT mutate the returned slice or insert/delete entries in m while iterating it.
func (m *OrderedMap[K, V]) ValuesView() []V {
	if m == nil {
		return nil
	}
	return m.vals
}

// All returns an iterator over key-value pairs in insertion order.
func (m *OrderedMap[K, V]) All() iter.Seq2[K, V] {
	return func(yield func(K, V) bool) {
		if m == nil {
			return
		}
		for i, k := range m.keys {
			if !yield(k, m.vals[i]) {
				return
			}
		}
	}
}

// Clone returns an independent shallow copy preserving insertion order.
func (m *OrderedMap[K, V]) Clone() *OrderedMap[K, V] {
	if m == nil {
		return NewOrderedMap[K, V](0)
	}
	return &OrderedMap[K, V]{
		index: maps.Clone(m.index),
		keys:  slices.Clone(m.keys),
		vals:  slices.Clone(m.vals),
	}
}
