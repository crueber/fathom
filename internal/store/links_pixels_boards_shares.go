package store

import (
	"context"
	"time"

	"github.com/crueber/fathom/internal/domain"
	"github.com/google/uuid"
)

// EntityEventKind identifies whether an entity analytics query targets link_events or pixel_events.
type EntityEventKind string

const (
	EntityEventLink  EntityEventKind = "link"
	EntityEventPixel EntityEventKind = "pixel"
)

// LinkPixelBoardShareStore defines Phase 6 persistence and analytics operations
// for short links, tracking pixels, boards/dashboards, and typed-FK shares.
type LinkPixelBoardShareStore interface {
	// Links CRUD + list
	ListAccessibleLinks(ctx context.Context, userID uuid.UUID, isAdmin bool) ([]domain.AccessibleLink, error)
	ListTeamLinks(ctx context.Context, teamID uuid.UUID) ([]domain.Link, error)
	GetLinkByID(ctx context.Context, id uuid.UUID) (domain.Link, error)
	GetLinkBySlug(ctx context.Context, slug string) (domain.Link, error)
	GetLinkBySlugPublic(ctx context.Context, slug string) (domain.Link, error)
	CreateLink(ctx context.Context, link domain.Link) (domain.Link, error)
	UpdateLink(ctx context.Context, link domain.Link) (domain.Link, error)
	DeleteLink(ctx context.Context, id uuid.UUID) error

	// Pixels CRUD + list
	ListAccessiblePixels(ctx context.Context, userID uuid.UUID, isAdmin bool) ([]domain.AccessiblePixel, error)
	ListTeamPixels(ctx context.Context, teamID uuid.UUID) ([]domain.Pixel, error)
	GetPixelByID(ctx context.Context, id uuid.UUID) (domain.Pixel, error)
	GetPixelBySlug(ctx context.Context, slug string) (domain.Pixel, error)
	GetPixelBySlugPublic(ctx context.Context, slug string) (domain.Pixel, error)
	CreatePixel(ctx context.Context, pixel domain.Pixel) (domain.Pixel, error)
	UpdatePixel(ctx context.Context, pixel domain.Pixel) (domain.Pixel, error)
	DeletePixel(ctx context.Context, id uuid.UUID) error

	// Link & Pixel event ingestion + analytics
	RecordLinkEvent(ctx context.Context, hit domain.EntityHitEnvelope) error
	RecordPixelEvent(ctx context.Context, hit domain.EntityHitEnvelope) error
	GetEntityListCharts(ctx context.Context, kind EntityEventKind, ids []uuid.UUID, startAt, endAt time.Time, tz string) (map[uuid.UUID]domain.EntityListChart, error)
	GetEntityStats(ctx context.Context, kind EntityEventKind, entityID uuid.UUID, startAt, endAt time.Time) (domain.StatsSummary, error)
	GetEntityPageviewsSeries(ctx context.Context, kind EntityEventKind, entityID uuid.UUID, startAt, endAt time.Time, tz, unit string) (domain.PageviewsSeries, error)
	GetEntityMetrics(ctx context.Context, kind EntityEventKind, entityID uuid.UUID, metricType string, startAt, endAt time.Time, limit, offset int) ([]domain.MetricRow, error)
	GetEntityDateRange(ctx context.Context, kind EntityEventKind, entityID uuid.UUID) (domain.DateRange, error)

	// Boards CRUD
	ListAccessibleBoards(ctx context.Context, userID uuid.UUID, isAdmin bool) ([]domain.AccessibleBoard, error)
	ListTeamBoards(ctx context.Context, teamID uuid.UUID) ([]domain.Board, error)
	GetBoardByID(ctx context.Context, id uuid.UUID) (domain.Board, error)
	GetDashboardByUserID(ctx context.Context, userID uuid.UUID) (domain.Board, error)
	CreateBoard(ctx context.Context, board domain.Board) (domain.Board, error)
	UpsertDashboard(ctx context.Context, userID uuid.UUID, board domain.Board) (domain.Board, error)
	UpdateBoard(ctx context.Context, board domain.Board) (domain.Board, error)
	DeleteBoard(ctx context.Context, id uuid.UUID) error

	// Shares CRUD
	ListSharesByEntity(ctx context.Context, entityType domain.ShareEntityType, entityID uuid.UUID) ([]domain.Share, error)
	GetShareByID(ctx context.Context, id uuid.UUID) (domain.Share, error)
	GetShareBySlug(ctx context.Context, slug string) (domain.Share, error)
	CreateShare(ctx context.Context, share domain.Share) (domain.Share, error)
	UpdateShare(ctx context.Context, share domain.Share) (domain.Share, error)
	DeleteShare(ctx context.Context, id uuid.UUID) error
	DeleteSharesByEntity(ctx context.Context, entityType domain.ShareEntityType, entityID uuid.UUID) error
	DeleteTeamSharesByCreator(ctx context.Context, teamID, userID uuid.UUID) error
}
