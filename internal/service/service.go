// Package service implements Fathom's Phase 1 application operations:
// OIDC login & group/team synchronization, sessions, API keys, SSO settings,
// teams, users, websites, and default-deny RBAC.
package service

import (
	"context"
	"errors"
	"time"

	"github.com/crueber/fathom/internal/config"
	"github.com/crueber/fathom/internal/store"
)

// Service coordinates domain operations against store.MetadataStore and optional store.AnalyticsStore / store.EventSessionStore / store.ReportStore / store.LinkPixelBoardShareStore / store.ReplayErrorStore.
type Service struct {
	store           store.MetadataStore
	analytics       store.AnalyticsStore
	eventSessions   store.EventSessionStore
	reports         store.ReportStore
	lpbs            store.LinkPixelBoardShareStore
	replayErrors    store.ReplayErrorStore
	cfg             config.Config
	now             func() time.Time
	shareScopeCache shareScopeCache
}

// New constructs a Service backed by st and runtime cfg.
func New(st store.MetadataStore, cfg config.Config) *Service {
	if cfg.SessionHours <= 0 {
		cfg.SessionHours = 24
	}
	if cfg.DefaultLocale == "" {
		cfg.DefaultLocale = "en-US"
	}
	analytics, _ := st.(store.AnalyticsStore)
	eventSessions, _ := st.(store.EventSessionStore)
	reports, _ := st.(store.ReportStore)
	lpbs, _ := st.(store.LinkPixelBoardShareStore)
	replayErrors, _ := st.(store.ReplayErrorStore)
	return &Service{
		store:         st,
		analytics:     analytics,
		eventSessions: eventSessions,
		reports:       reports,
		lpbs:          lpbs,
		replayErrors:  replayErrors,
		cfg:           cfg,
		now:           func() time.Time { return time.Now().UTC() },
	}
}

func (s *Service) requireReplayErrorStore() error {
	if s.replayErrors == nil {
		return errors.New("replay/error store unavailable")
	}
	return nil
}

// Ping verifies underlying store connectivity.
func (s *Service) Ping(ctx context.Context) error {
	return s.store.Ping(ctx)
}
