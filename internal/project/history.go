package project

import (
	"errors"
	"time"
)

// History is an undo/redo stack. Each edit stores a full snapshot of the
// project before and after, which keeps every command trivially reversible.
type History struct {
	p       *Project
	undo    []step
	redo    []step
	maxSize int

	lastKey string
	lastAt  time.Time
}

type step struct {
	name          string
	before, after *Project
}

// NewHistory wraps p. maxSize bounds retained undo steps (<=0 means 100).
func NewHistory(p *Project, maxSize int) *History {
	if maxSize <= 0 {
		maxSize = 100
	}
	return &History{p: p, maxSize: maxSize}
}

// Project returns the current document.
func (h *History) Project() *Project { return h.p }

// Edit applies fn to a copy of the project. If fn returns an error the
// project is unchanged and nothing is recorded. A successful edit clears the
// redo stack.
func (h *History) Edit(name string, fn func(*Project) error) error {
	return h.EditKeyed(name, "", time.Time{}, 0, fn)
}

// EditKeyed is Edit with coalescing: if the previous successful edit had the
// same non-empty key and happened within window before now, the two merge
// into a single undo step (continuous gestures such as wheel zoom).
func (h *History) EditKeyed(name, key string, now time.Time, window time.Duration, fn func(*Project) error) error {
	next := h.p.Clone()
	if err := fn(next); err != nil {
		return err
	}
	if Equal(h.p, next) {
		return nil // no-op edits are not recorded
	}
	if key != "" && key == h.lastKey && len(h.undo) > 0 && now.Sub(h.lastAt) <= window {
		h.undo[len(h.undo)-1].after = next
		h.redo = nil
		h.p = next
		h.lastAt = now
		return nil
	}
	h.lastKey, h.lastAt = key, now
	h.undo = append(h.undo, step{name, h.p, next})
	if len(h.undo) > h.maxSize {
		h.undo = append([]step(nil), h.undo[len(h.undo)-h.maxSize:]...)
	}
	h.redo = nil
	h.p = next
	return nil
}

// CanUndo and CanRedo report availability.
func (h *History) CanUndo() bool { return len(h.undo) > 0 }
func (h *History) CanRedo() bool { return len(h.redo) > 0 }

// Undo reverts the last edit and returns its name.
func (h *History) Undo() (string, error) {
	if !h.CanUndo() {
		return "", errors.New("history: nothing to undo")
	}
	s := h.undo[len(h.undo)-1]
	h.undo = h.undo[:len(h.undo)-1]
	h.redo = append(h.redo, s)
	h.lastKey = ""
	h.p = s.before
	return s.name, nil
}

// Redo re-applies the last undone edit and returns its name.
func (h *History) Redo() (string, error) {
	if !h.CanRedo() {
		return "", errors.New("history: nothing to redo")
	}
	s := h.redo[len(h.redo)-1]
	h.redo = h.redo[:len(h.redo)-1]
	h.undo = append(h.undo, s)
	h.lastKey = ""
	h.p = s.after
	return s.name, nil
}
