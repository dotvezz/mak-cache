package lru

import "container/list"

type Tracker struct {
	items map[string]*list.Element
	order *list.List
}

func NewTracker() *Tracker {
	return &Tracker{
		items: make(map[string]*list.Element),
		order: list.New(),
	}
}

func (t *Tracker) Touch(k string) {
	if el, ok := t.items[k]; ok {
		t.order.MoveToFront(el)
		return
	}

	t.items[k] = t.order.PushFront(k)
}

func (t Tracker) Pop() (string, bool) {
	if t.order.Len() == 0 {
		return "", false
	}

	el := t.order.Back()
	if el == nil {
		return "", false
	}

	k := el.Value.(string)
	t.order.Remove(el)
	delete(t.items, k)

	return k, true
}

func (t *Tracker) Remove(k string) bool {
	if el, ok := t.items[k]; ok {
		t.order.Remove(el)
		return true
	}

	return false
}
