package readcache

import (
	"container/list"
	"sync"
)

// memory is this process's own copies, the least lately used of which go
// first when they come to more than its limit.
type memory struct {
	mu    sync.Mutex
	limit int64
	size  int64
	order *list.List
	items map[string]*list.Element
}

type held struct {
	key  string
	copy *kept
	size int64
}

func newMemory(limit int64) *memory {
	return &memory{limit: limit, order: list.New(), items: map[string]*list.Element{}}
}

func (m *memory) get(key string) *kept {
	m.mu.Lock()
	defer m.mu.Unlock()
	found, ok := m.items[key]
	if !ok {
		return nil
	}
	m.order.MoveToFront(found)
	return found.Value.(*held).copy //nolint:forcetypeassert // only held is stored
}

func (m *memory) put(key string, copied *kept, size int64) {
	size += int64(len(key)) + 256
	if size > m.limit/4 {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.remove(m.items[key])
	m.items[key] = m.order.PushFront(&held{key: key, copy: copied, size: size})
	m.size += size
	for m.size > m.limit {
		m.remove(m.order.Back())
	}
}

func (m *memory) remove(e *list.Element) {
	if e == nil {
		return
	}
	h := e.Value.(*held) //nolint:forcetypeassert // only held is stored
	m.order.Remove(e)
	delete(m.items, h.key)
	m.size -= h.size
}

func (m *memory) stat() (entries int, size int64) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return len(m.items), m.size
}
