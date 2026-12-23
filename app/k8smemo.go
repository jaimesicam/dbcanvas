package main

import "sync"

// k8smemo.go: what was already read out of an object. A board is built again for every change, and
// of three hundred objects one has changed: the other cards, selectors and pod specs are the same.

type k8sMemo struct {
	mu   sync.Mutex
	of   k8sMemoKey
	vals map[string]any
}

// k8sMemoKey tells whether an item still is the one that was read. An item is decoded once and not
// written to; what is filled in afterwards (a capture's namespace) is in here.
type k8sMemoKey struct {
	spec, status, raw *byte
	ns, kind, deleted string
	labels, owners    int
}

func k8sFirstByte(b []byte) *byte {
	if len(b) == 0 {
		return nil
	}
	return &b[0]
}

// k8sRemember returns what f reads out of the object, from memory when it was read before. The
// value is shared: nobody may write to it.
func k8sRemember[T any](it *k3dRawItem, what string, f func() T) T {
	m := it.memo
	if m == nil {
		return f()
	}
	key := k8sMemoKey{k8sFirstByte(it.Spec), k8sFirstByte(it.Status), k8sFirstByte(it.Raw),
		it.Metadata.Namespace, it.Kind, it.Metadata.DeletionTimestamp, len(it.Metadata.Labels), len(it.Metadata.OwnerReferences)}
	m.mu.Lock()
	if m.of != key {
		m.of, m.vals = key, map[string]any{}
	}
	v, ok := m.vals[what].(T)
	m.mu.Unlock()
	if ok {
		return v
	}
	v = f() // not under the lock: f may remember something itself
	m.mu.Lock()
	if m.of == key {
		m.vals[what] = v
	}
	m.mu.Unlock()
	return v
}
