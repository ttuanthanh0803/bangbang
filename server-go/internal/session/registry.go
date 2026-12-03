package session

import "sync"

// OnlineRegistry ensures at most one active GATE session holds a given profile at once.
type OnlineRegistry struct {
	mu     sync.Mutex
	active map[int64]uint64
	nextID uint64
}

// NewOnlineRegistry creates an empty online profile registry.
func NewOnlineRegistry() *OnlineRegistry {
	return &OnlineRegistry{
		active: make(map[int64]uint64),
	}
}

// Acquire claims the exclusive online slot for profileID and returns a release callback.
func (r *OnlineRegistry) Acquire(profileID int64) (func(), bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, busy := r.active[profileID]; busy {
		return nil, false
	}
	r.nextID++
	token := r.nextID
	r.active[profileID] = token
	return func() {
		r.mu.Lock()
		if cur, ok := r.active[profileID]; ok && cur == token {
			delete(r.active, profileID)
		}
		r.mu.Unlock()
	}, true
}

// IsOnline reports whether profileID currently holds an active GATE slot.
func (r *OnlineRegistry) IsOnline(profileID int64) bool {
	r.mu.Lock()
	_, ok := r.active[profileID]
	r.mu.Unlock()
	return ok
}
