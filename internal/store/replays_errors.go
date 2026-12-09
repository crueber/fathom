package store

import (
	"context"
	"time"

	"github.com/crueber/fathom/internal/domain"
	"github.com/google/uuid"
)

// ReplayErrorStore defines Phase 7 persistence and query operations for
// website recorder configuration, session replays, heatmaps, and error tracking.
type ReplayErrorStore interface {
	// Website recorder configuration
	UpdateWebsiteRecorderConfig(ctx context.Context, websiteID uuid.UUID, enabled bool, cfg domain.ReplayConfig, updatedAt time.Time) (domain.Website, error)
	GetRecorderPublicConfig(ctx context.Context, websiteID uuid.UUID) (domain.RecorderPublicConfig, error)

	// Session replays
	RecordReplayChunk(ctx context.Context, chunk domain.ReplayChunkInput) error
	ListReplays(ctx context.Context, q domain.ReplayListQuery) (domain.ReplayListResult, error)
	GetReplayByVisit(ctx context.Context, websiteID, visitID uuid.UUID) (domain.ReplayDetail, error)
	DeleteReplayByVisit(ctx context.Context, websiteID, visitID uuid.UUID) error
	SaveReplay(ctx context.Context, saved domain.SavedReplay) (domain.SavedReplay, error)
	UnsaveReplay(ctx context.Context, websiteID, visitID uuid.UUID) error

	// Heatmaps
	RecordHeatmapEvents(ctx context.Context, events []domain.HeatmapEventInput) error
	ListHeatmapPages(ctx context.Context, websiteID uuid.UUID, startAt, endAt time.Time, device string, limit int) ([]domain.HeatmapPageRow, error)
	GetHeatmapSummary(ctx context.Context, websiteID uuid.UUID, urlPath string, startAt, endAt time.Time, device string) (domain.HeatmapSummary, error)

	// Error tracking & rate limits
	AcquireErrorRateQuota(ctx context.Context, websiteID uuid.UUID, bucketMinute time.Time, limit int) (allowed bool, count int, err error)
	RecordErrorEvent(ctx context.Context, input domain.ErrorEventInput) (domain.ErrorIssue, domain.ErrorEvent, error)
	ListErrorIssues(ctx context.Context, q domain.ErrorListQuery) (domain.ErrorListResult, error)
	GetErrorIssue(ctx context.Context, websiteID, issueID uuid.UUID) (domain.ErrorIssue, error)
	ListErrorEventsByIssue(ctx context.Context, websiteID, issueID uuid.UUID, page, pageSize int) ([]domain.ErrorEvent, int, error)
	UpdateErrorIssueStatus(ctx context.Context, websiteID, issueID uuid.UUID, status string, resolvedBy *uuid.UUID, now time.Time) (domain.ErrorIssue, error)
	DeleteErrorIssue(ctx context.Context, websiteID, issueID uuid.UUID) error
	GetErrorStats(ctx context.Context, websiteID uuid.UUID, startAt, endAt time.Time) (domain.ErrorStats, error)
	GetErrorSeries(ctx context.Context, websiteID uuid.UUID, issueID *uuid.UUID, startAt, endAt time.Time, tz, unit string) ([]domain.ErrorTimePoint, error)

	// Retention pruning
	PruneExpiredPhase7Data(ctx context.Context, cutoff time.Time) (int64, error)
}
