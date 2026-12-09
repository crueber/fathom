package domain

import (
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
)

// Structural and cardinality limits for boards and shares.
const (
	MaxBoardRows          = 50
	MaxBoardColumnsPerRow = 12
	MaxBoardComponents    = 100
	MaxBoardPropsKeys     = 32
	MaxShareSectionsKeys  = 32
)

// Board type constants matching Umami v3.5 board classifications.
const (
	BoardTypeDashboard = "dashboard"
	BoardTypeMixed     = "mixed"
	BoardTypeWebsite   = "website"
	BoardTypePixel     = "pixel"
	BoardTypeLink      = "link"
)

// IsValidBoardType reports whether t is a supported board_type value.
func IsValidBoardType(t string) bool {
	return t == BoardTypeDashboard || t == BoardTypeMixed || t == BoardTypeWebsite || t == BoardTypePixel || t == BoardTypeLink
}

// Link represents a tracked short-link redirect owned by a user or a team.
type Link struct {
	ID        uuid.UUID  `json:"id"`
	Name      string     `json:"name"`
	URL       string     `json:"url"`
	Slug      string     `json:"slug"`
	UserID    *uuid.UUID `json:"userId,omitempty"`
	TeamID    *uuid.UUID `json:"teamId,omitempty"`
	CreatedAt time.Time  `json:"createdAt"`
	UpdatedAt time.Time  `json:"updatedAt"`
}

// AccessibleLink enriches Link with workspace ownership context and effective permissions.
type AccessibleLink struct {
	Link
	WorkspaceType string `json:"workspaceType"`
	TeamName      string `json:"teamName,omitempty"`
	EffectiveRole string `json:"effectiveRole"`
	CanWrite      bool   `json:"canWrite"`
	CanManage     bool   `json:"canManage"`
}

// Pixel represents a 1x1 tracking pixel owned by a user or a team.
type Pixel struct {
	ID        uuid.UUID  `json:"id"`
	Name      string     `json:"name"`
	Slug      string     `json:"slug"`
	UserID    *uuid.UUID `json:"userId,omitempty"`
	TeamID    *uuid.UUID `json:"teamId,omitempty"`
	CreatedAt time.Time  `json:"createdAt"`
	UpdatedAt time.Time  `json:"updatedAt"`
}

// AccessiblePixel enriches Pixel with workspace ownership context and effective permissions.
type AccessiblePixel struct {
	Pixel
	WorkspaceType string `json:"workspaceType"`
	TeamName      string `json:"teamName,omitempty"`
	EffectiveRole string `json:"effectiveRole"`
	CanWrite      bool   `json:"canWrite"`
	CanManage     bool   `json:"canManage"`
}

// EntityHitEnvelope is the normalized denormalized event row persisted in link_events or pixel_events.
type EntityHitEnvelope struct {
	EventID        uuid.UUID
	EntityID       uuid.UUID
	SessionID      uuid.UUID
	VisitID        uuid.UUID
	CreatedAt      time.Time
	URLPath        string
	URLQuery       string
	UTMSource      string
	UTMMedium      string
	UTMCampaign    string
	UTMContent     string
	UTMTerm        string
	ReferrerDomain string
	Hostname       string
	Browser        string
	OS             string
	Device         string
	Screen         string
	Language       string
	Country        string
	Region         string
	City           string
}

// TruncateRunes truncates s to at most maxLen Unicode runes.
func TruncateRunes(s string, maxLen int) string {
	if maxLen <= 0 {
		return ""
	}
	if len(s) <= maxLen {
		return s
	}
	if utf8.RuneCountInString(s) <= maxLen {
		return s
	}
	runes := []rune(s)
	return string(runes[:maxLen])
}

// NormalizeEntityHit fills missing IDs/timestamps and enforces column rune limits on hit.
func NormalizeEntityHit(hit EntityHitEnvelope, now time.Time) EntityHitEnvelope {
	if hit.EventID == uuid.Nil {
		hit.EventID = uuid.New()
	}
	if hit.SessionID == uuid.Nil {
		hit.SessionID = uuid.New()
	}
	if hit.VisitID == uuid.Nil {
		hit.VisitID = hit.SessionID
	}
	if hit.CreatedAt.IsZero() {
		if now.IsZero() {
			now = time.Now().UTC()
		}
		hit.CreatedAt = now
	}
	hit.URLPath = TruncateRunes(hit.URLPath, 500)
	hit.URLQuery = TruncateRunes(hit.URLQuery, 500)
	hit.UTMSource = TruncateRunes(hit.UTMSource, 255)
	hit.UTMMedium = TruncateRunes(hit.UTMMedium, 255)
	hit.UTMCampaign = TruncateRunes(hit.UTMCampaign, 255)
	hit.UTMContent = TruncateRunes(hit.UTMContent, 255)
	hit.UTMTerm = TruncateRunes(hit.UTMTerm, 255)
	hit.ReferrerDomain = TruncateRunes(hit.ReferrerDomain, 500)
	hit.Hostname = TruncateRunes(hit.Hostname, 100)
	hit.Browser = TruncateRunes(hit.Browser, 20)
	hit.OS = TruncateRunes(hit.OS, 20)
	hit.Device = TruncateRunes(hit.Device, 20)
	hit.Screen = TruncateRunes(hit.Screen, 11)
	hit.Language = TruncateRunes(hit.Language, 35)
	hit.Country = TruncateRunes(strings.TrimSpace(hit.Country), 2)
	hit.Region = TruncateRunes(hit.Region, 20)
	hit.City = TruncateRunes(hit.City, 50)
	return hit
}

// EntityListChart holds bucketed sparkline hit counts and total hits for a link or pixel.
type EntityListChart struct {
	Values []int64 `json:"values"`
	Total  int64   `json:"total"`
}

// BoardComponent represents a single widget or entity card placed inside a board column.
type BoardComponent struct {
	Type        string         `json:"type"`
	EntityType  string         `json:"entityType,omitempty"`
	EntityID    *uuid.UUID     `json:"entityId,omitempty"`
	WebsiteID   *uuid.UUID     `json:"websiteId,omitempty"`
	Title       string         `json:"title,omitempty"`
	Description string         `json:"description,omitempty"`
	Props       map[string]any `json:"props,omitempty"`
}

// BoardColumn represents a column within a board row.
type BoardColumn struct {
	ID        string          `json:"id,omitempty"`
	Size      int             `json:"size,omitempty"`
	Component *BoardComponent `json:"component,omitempty"`
}

// BoardRow represents a horizontal row of columns in a board layout.
type BoardRow struct {
	ID      string        `json:"id,omitempty"`
	Columns []BoardColumn `json:"columns"`
}

// BoardParameters preserves Umami v3.5 board layout JSON alongside optional top-level entity bindings.
type BoardParameters struct {
	Rows      []BoardRow `json:"rows"`
	WebsiteID *uuid.UUID `json:"websiteId,omitempty"`
	PixelID   *uuid.UUID `json:"pixelId,omitempty"`
	LinkID    *uuid.UUID `json:"linkId,omitempty"`
}

// ValidateBoardParametersShape enforces structural size bounds on a board layout.
func ValidateBoardParametersShape(params BoardParameters) error {
	if len(params.Rows) > MaxBoardRows {
		return fmt.Errorf("%w: board rows exceed maximum of %d", ErrValidation, MaxBoardRows)
	}
	totalComponents := 0
	for _, row := range params.Rows {
		if len(row.Columns) > MaxBoardColumnsPerRow {
			return fmt.Errorf("%w: board row columns exceed maximum of %d", ErrValidation, MaxBoardColumnsPerRow)
		}
		for _, col := range row.Columns {
			if col.Component == nil {
				continue
			}
			totalComponents++
			if totalComponents > MaxBoardComponents {
				return fmt.Errorf("%w: board components exceed maximum of %d", ErrValidation, MaxBoardComponents)
			}
			if len(col.Component.Props) > MaxBoardPropsKeys {
				return fmt.Errorf("%w: board component props exceed maximum of %d keys", ErrValidation, MaxBoardPropsKeys)
			}
		}
	}
	return nil
}

// Board represents a saved analytics dashboard or multi-widget board owned by a user or team.
type Board struct {
	ID          uuid.UUID       `json:"id"`
	Type        string          `json:"type"`
	Name        string          `json:"name"`
	Description string          `json:"description"`
	Parameters  BoardParameters `json:"parameters"`
	UserID      *uuid.UUID      `json:"userId,omitempty"`
	TeamID      *uuid.UUID      `json:"teamId,omitempty"`
	CreatedAt   time.Time       `json:"createdAt"`
	UpdatedAt   time.Time       `json:"updatedAt"`
}

// AccessibleBoard enriches Board with workspace ownership context and effective permissions.
type AccessibleBoard struct {
	Board
	WorkspaceType string `json:"workspaceType"`
	TeamName      string `json:"teamName,omitempty"`
	EffectiveRole string `json:"effectiveRole"`
	CanWrite      bool   `json:"canWrite"`
	CanManage     bool   `json:"canManage"`
}

// ShareEntityType identifies the target entity kind of a public share.
type ShareEntityType string

const (
	ShareEntityWebsite ShareEntityType = "website"
	ShareEntityLink    ShareEntityType = "link"
	ShareEntityPixel   ShareEntityType = "pixel"
	ShareEntityBoard   ShareEntityType = "board"
)

// IsValid reports whether t is a supported share entity type.
func (t ShareEntityType) IsValid() bool {
	return t == ShareEntityWebsite || t == ShareEntityLink || t == ShareEntityPixel || t == ShareEntityBoard
}

// WebsiteShareSections lists the canonical section keys configurable on website shares.
var WebsiteShareSections = []string{
	"overview",
	"realtime",
	"events",
	"sessions",
	"reports",
	"breakdown",
	"goals",
	"funnels",
	"journeys",
	"retention",
	"attribution",
	"utm",
	"revenue",
	"performance",
	"compare",
}

// IsValidWebsiteShareSection reports whether section is a canonical website share section key.
func IsValidWebsiteShareSection(section string) bool {
	return slices.Contains(WebsiteShareSections, section)
}

// ShareParameters configures public share filter access, theme override, and section visibility.
type ShareParameters struct {
	AllowFilter *bool           `json:"allowFilter,omitempty"`
	Theme       string          `json:"theme,omitempty"`
	Sections    map[string]bool `json:"sections"`
}

// IsSectionAllowed reports whether section is visible under this share's configuration.
// A nil Sections map allows all sections by default; otherwise the section must be enabled.
func (p ShareParameters) IsSectionAllowed(section string) bool {
	if p.Sections == nil {
		return true
	}
	return p.Sections[section]
}

// IsFilterAllowed reports whether interactive filtering is enabled on this share (defaults to true).
func (p ShareParameters) IsFilterAllowed() bool {
	return p.AllowFilter == nil || *p.AllowFilter
}

// Share represents a public share link backed by a typed foreign key to one entity.
type Share struct {
	ID         uuid.UUID       `json:"id"`
	Slug       string          `json:"slug"`
	Name       string          `json:"name"`
	EntityType ShareEntityType `json:"entityType"`
	EntityID   uuid.UUID       `json:"entityId"`
	WebsiteID  *uuid.UUID      `json:"websiteId,omitempty"`
	LinkID     *uuid.UUID      `json:"linkId,omitempty"`
	PixelID    *uuid.UUID      `json:"pixelId,omitempty"`
	BoardID    *uuid.UUID      `json:"boardId,omitempty"`
	CreatedBy  *uuid.UUID      `json:"createdBy,omitempty"`
	Parameters ShareParameters `json:"parameters"`
	CreatedAt  time.Time       `json:"createdAt"`
	UpdatedAt  time.Time       `json:"updatedAt"`
}

// ShareTokenPayload is the signed HMAC-SHA256 claim set authorizing public share read queries.
type ShareTokenPayload struct {
	ShareID    uuid.UUID       `json:"shareId"`
	Slug       string          `json:"slug"`
	EntityType ShareEntityType `json:"entityType"`
	EntityID   uuid.UUID       `json:"entityId"`
	WebsiteIDs []uuid.UUID     `json:"websiteIds,omitempty"`
	LinkIDs    []uuid.UUID     `json:"linkIds,omitempty"`
	PixelIDs   []uuid.UUID     `json:"pixelIds,omitempty"`
	Parameters ShareParameters `json:"parameters"`
	BoardID    *uuid.UUID      `json:"boardId,omitempty"`
}

// DashboardPortfolioItem pairs an accessible website with its summary stats and active visitor count.
type DashboardPortfolioItem struct {
	Website AccessibleWebsite `json:"website"`
	Stats   StatsSummary      `json:"stats"`
	Active  int64             `json:"active"`
}

// DashboardSummary aggregates home dashboard totals across accessible websites, links, pixels, and boards.
type DashboardSummary struct {
	WebsitesCount  int                      `json:"websitesCount"`
	LinksCount     int                      `json:"linksCount"`
	PixelsCount    int                      `json:"pixelsCount"`
	BoardsCount    int                      `json:"boardsCount"`
	TotalPageviews int64                    `json:"totalPageviews"`
	TotalVisitors  int64                    `json:"totalVisitors"`
	ActiveNow      int64                    `json:"activeNow"`
	Portfolio      []DashboardPortfolioItem `json:"portfolio"`
}
