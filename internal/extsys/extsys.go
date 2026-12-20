// Package extsys is the design of an optional adapter to the system a manager keeps their cases in. No real
// provider is chosen or contacted: only the local Simulator implements Provider. The adapter maps Domofon's
// identifiers to the provider's, classifies failures for retrying, and never creates a case twice.
package extsys

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/mleczakm/domofon/internal/store"
)

// Errors a provider returns. The adapter decides what to do with each.
var (
	// ErrTemporary: try again later (network, 5xx, rate limit).
	ErrTemporary = errors.New("extsys: temporary failure")
	// ErrPermanent: do not retry (rejected data, no access).
	ErrPermanent = errors.New("extsys: permanent failure")
	// ErrConflict: the provider's case changed in a way that needs a person's decision.
	ErrConflict = errors.New("extsys: conflict")
)

// CaseData is what is sent to the provider when an issue is created there.
type CaseData struct {
	Key         string // idempotency key: the same key never creates a second case
	Title, Body string
	Category    string
}

// Event is something that happened to a case at the provider.
type Event struct {
	ID    string // unique per event; importing it twice has no effect
	ExtID string
	Note  string // text of the manager's answer, "" for a pure status change
}

// Provider is the part of an external system the adapter needs.
type Provider interface {
	Name() string
	Create(ctx context.Context, c CaseData) (extID string, err error)
	Events(ctx context.Context, since string) ([]Event, error)
}

// Adapter sends issues to a provider and imports its events.
type Adapter struct {
	Store    *store.Store
	Provider Provider
}

// Classify says how a failure is handled: retry, fail or decide.
func Classify(err error) string {
	switch {
	case err == nil:
		return "ok"
	case errors.Is(err, ErrTemporary):
		return "retry"
	case errors.Is(err, ErrConflict):
		return "decide"
	}
	return "fail"
}

// Push creates the case at the provider unless the issue is already linked; calling it again after any
// failure, including a crash between the provider's answer and saving the link, creates no second case
// because the provider gets the same idempotency key.
func (a *Adapter) Push(ctx context.Context, tenantID, issueID int64) (string, error) {
	if id, err := a.Store.ExtLink(ctx, a.Provider.Name(), issueID); err != nil || id != "" {
		return id, err
	}
	issue, err := a.Store.IssueByID(ctx, tenantID, issueID)
	if err != nil {
		return "", err
	}
	if issue.Visibility == "private" {
		return "", fmt.Errorf("%w: a private issue is not sent to an external system", ErrPermanent)
	}
	entries, err := a.Store.Entries(ctx, tenantID, issueID, 0)
	if err != nil {
		return "", err
	}
	body := ""
	for _, e := range entries {
		if e.Kind == "to_manager" {
			body = e.Body
			break
		}
	}
	extID, err := a.Provider.Create(ctx, CaseData{Key: fmt.Sprintf("domofon:%d:%d", tenantID, issueID), Title: issue.Title, Body: body, Category: issue.Category})
	if err != nil {
		return "", err
	}
	if err := a.Store.SaveExtLink(ctx, a.Provider.Name(), issueID, extID); err != nil {
		return "", err
	}
	return extID, nil
}

// Import takes the provider's events and adds the answers to the issues they belong to. An event that was
// imported before, or that belongs to no known case, changes nothing. It returns the number of new answers.
func (a *Adapter) Import(ctx context.Context, since string) (int, error) {
	return a.importEvents(ctx, since, 0)
}

// ImportForTenant restricts an administrator's import to their community.
func (a *Adapter) ImportForTenant(ctx context.Context, since string, tenantID int64) (int, error) {
	if tenantID <= 0 {
		return 0, fmt.Errorf("community is required")
	}
	return a.importEvents(ctx, since, tenantID)
}

func (a *Adapter) importEvents(ctx context.Context, since string, onlyTenant int64) (int, error) {
	events, err := a.Provider.Events(ctx, since)
	if err != nil {
		return 0, err
	}
	n := 0
	for _, ev := range events {
		tenantID, issueID, err := a.Store.IssueOfExt(ctx, a.Provider.Name(), ev.ExtID)
		if err != nil {
			continue // not one of ours
		}
		if onlyTenant != 0 && tenantID != onlyTenant {
			continue
		}
		fresh, err := a.Store.RecordExtEvent(ctx, a.Provider.Name(), ev.ID, tenantID, issueID, strings.TrimSpace(ev.Note))
		if err != nil {
			return n, err
		}
		if !fresh || strings.TrimSpace(ev.Note) == "" {
			continue
		}
		n++
	}
	return n, nil
}
