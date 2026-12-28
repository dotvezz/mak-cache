package lru

import "testing"

func TestTracker_PopEmpty(t *testing.T) {
	tr := NewTracker()
	if k, ok := tr.Pop(); ok || k != "" {
		t.Fatalf("Pop() on empty tracker = (%q, %v), want (\"\", false)", k, ok)
	}
}

func TestTracker_TouchAndPopOrder(t *testing.T) {
	tr := NewTracker()
	tr.Touch("a")
	tr.Touch("b")
	tr.Touch("c")

	// Least recently used should be popped first: a, b, c.
	want := []string{"a", "b", "c"}
	for _, w := range want {
		got, ok := tr.Pop()
		if !ok || got != w {
			t.Fatalf("Pop() = (%q, %v), want (%q, true)", got, ok, w)
		}
	}

	if k, ok := tr.Pop(); ok || k != "" {
		t.Fatalf("Pop() after draining = (%q, %v), want (\"\", false)", k, ok)
	}
}

func TestTracker_TouchMovesToFront(t *testing.T) {
	tr := NewTracker()
	tr.Touch("a")
	tr.Touch("b")
	tr.Touch("c")
	tr.Touch("a") // "a" becomes most recently used; "b" is now LRU.

	want := []string{"b", "c", "a"}
	for _, w := range want {
		got, ok := tr.Pop()
		if !ok || got != w {
			t.Fatalf("Pop() = (%q, %v), want (%q, true)", got, ok, w)
		}
	}
}

func TestTracker_ReTouchAfterPop(t *testing.T) {
	tr := NewTracker()
	tr.Touch("a")
	tr.Touch("b")

	if got, ok := tr.Pop(); !ok || got != "a" {
		t.Fatalf("first Pop() = (%q, %v), want (\"a\", true)", got, ok)
	}

	tr.Touch("a")
	want := []string{"b", "a"}
	for _, w := range want {
		got, ok := tr.Pop()
		if !ok || got != w {
			t.Fatalf("Pop() = (%q, %v), want (%q, true)", got, ok, w)
		}
	}
}
