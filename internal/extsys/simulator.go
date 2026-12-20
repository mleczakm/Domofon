package extsys

import (
	"context"
	"fmt"
	"strings"
	"sync"
)

// Simulator is a local stand-in for a provider with programmable failures. It is the only Provider.
type Simulator struct {
	mu sync.Mutex
	// FailCreate lists errors returned by the next Create calls, one per call, before it succeeds.
	FailCreate []error
	// LoseAnswer makes the next Create succeed at the provider but return ErrTemporary (the answer got lost).
	LoseAnswer bool
	cases      map[string]string // idempotency key -> ext id
	Created    int               // cases that exist at the provider
	events     []Event
}

// Name of the provider.
func (s *Simulator) Name() string { return "simulator" }

// Create makes a case, or returns the one made for the same key.
func (s *Simulator) Create(_ context.Context, c CaseData) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.FailCreate) > 0 {
		err := s.FailCreate[0]
		s.FailCreate = s.FailCreate[1:]
		return "", err
	}
	if s.cases == nil {
		s.cases = map[string]string{}
	}
	id, ok := s.cases[c.Key]
	if !ok {
		s.Created++
		// The same issue keeps its identifier even after the in-memory simulator restarts.
		id = fmt.Sprintf("SIM-%s", strings.ReplaceAll(c.Key, ":", "-"))
		s.cases[c.Key] = id
	}
	if s.LoseAnswer {
		s.LoseAnswer = false
		return "", ErrTemporary
	}
	return id, nil
}

// Answer lets the "manager" answer a case.
func (s *Simulator) Answer(eventID, extID, note string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.events = append(s.events, Event{ID: eventID, ExtID: extID, Note: note})
}

// Events returns every event; the same events come again on every call, as from a provider that is polled.
func (s *Simulator) Events(context.Context, string) ([]Event, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]Event(nil), s.events...), nil
}

// FailNext makes the next Create call return err.
func (s *Simulator) FailNext(err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.FailCreate = append(s.FailCreate, err)
}

// LoseNextAnswer makes the next successful Create lose its answer (see LoseAnswer).
func (s *Simulator) LoseNextAnswer() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.LoseAnswer = true
}
