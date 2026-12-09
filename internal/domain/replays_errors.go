package domain

import (
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
)

// Mask level constants controlling DOM/input masking in the session recorder.
const (
	MaskLevelStrict   = "strict"
	MaskLevelBalanced = "balanced"
	MaskLevelMinimal  = "minimal"

	DefaultReplayMaxDuration   = 1800
	MaxReplayMaxDuration       = 86400
	MaxBlockSelectorLength     = 500
	MaxDecompressedReplayBytes = 10 << 20 // 10 MiB
	MaxReplayChunkIndex        = 511      // 0..511 (< 512 chunks per visit)
	MaxReplayVisitBytes        = 16 << 20 // 16 MiB cumulative chunk bytes per visit
	MaxReplayReadEvents        = 20_000
	MaxErrorMessageRunes       = 500
)

// Heatmap event type constants stored in heatmap_events.event_type.
const (
	HeatmapEventClick  int16 = 1
	HeatmapEventScroll int16 = 2
)

// Error issue status constants stored in error_issues.status.
const (
	ErrorStatusUnresolved = "unresolved"
	ErrorStatusResolved   = "resolved"
	ErrorStatusIgnored    = "ignored"
)

// IsValidMaskLevel reports whether level is a supported session recorder masking level.
func IsValidMaskLevel(level string) bool {
	return level == MaskLevelStrict || level == MaskLevelBalanced || level == MaskLevelMinimal
}

// IsValidHeatmapEventType reports whether eventType is 1 (click) or 2 (scroll).
func IsValidHeatmapEventType(eventType int16) bool {
	return eventType == HeatmapEventClick || eventType == HeatmapEventScroll
}

// IsValidErrorStatus reports whether status is a supported error_issues status.
func IsValidErrorStatus(status string) bool {
	return status == ErrorStatusUnresolved || status == ErrorStatusResolved || status == ErrorStatusIgnored
}

// ReplayConfig holds per-website session replay and heatmap recorder configuration.
type ReplayConfig struct {
	ReplayEnabled     bool    `json:"replayEnabled"`
	HeatmapEnabled    bool    `json:"heatmapEnabled"`
	SampleRate        float64 `json:"sampleRate"`
	HeatmapSampleRate float64 `json:"heatmapSampleRate"`
	MaskLevel         string  `json:"maskLevel"`
	MaxDuration       int     `json:"maxDuration"`
	BlockSelector     string  `json:"blockSelector"`
}

// DefaultReplayConfig returns the default privacy-safe recorder configuration for a website.
func DefaultReplayConfig() ReplayConfig {
	return ReplayConfig{
		ReplayEnabled:     true,
		HeatmapEnabled:    true,
		SampleRate:        1.0,
		HeatmapSampleRate: 1.0,
		MaskLevel:         MaskLevelBalanced,
		MaxDuration:       DefaultReplayMaxDuration,
		BlockSelector:     "",
	}
}

// Normalize fills empty optional fields with safe defaults and trims whitespace.
func (c ReplayConfig) Normalize() ReplayConfig {
	c.MaskLevel = strings.ToLower(strings.TrimSpace(c.MaskLevel))
	if c.MaskLevel == "" {
		c.MaskLevel = MaskLevelBalanced
	}
	if c.MaxDuration <= 0 {
		c.MaxDuration = DefaultReplayMaxDuration
	}
	c.BlockSelector = strings.TrimSpace(c.BlockSelector)
	return c
}

// Validate checks bounds and enum values for ReplayConfig.
func (c ReplayConfig) Validate() error {
	level := strings.ToLower(strings.TrimSpace(c.MaskLevel))
	if level != "" && !IsValidMaskLevel(level) {
		return fmt.Errorf("%w: invalid maskLevel %q (must be strict, balanced, or minimal)", ErrValidation, c.MaskLevel)
	}
	if c.SampleRate < 0 || c.SampleRate > 1 {
		return fmt.Errorf("%w: sampleRate must be between 0 and 1", ErrValidation)
	}
	if c.HeatmapSampleRate < 0 || c.HeatmapSampleRate > 1 {
		return fmt.Errorf("%w: heatmapSampleRate must be between 0 and 1", ErrValidation)
	}
	if c.MaxDuration < 0 || c.MaxDuration > MaxReplayMaxDuration {
		return fmt.Errorf("%w: maxDuration must be between 0 and %d seconds", ErrValidation, MaxReplayMaxDuration)
	}
	if len(strings.TrimSpace(c.BlockSelector)) > MaxBlockSelectorLength {
		return fmt.Errorf("%w: blockSelector exceeds %d characters", ErrValidation, MaxBlockSelectorLength)
	}
	return nil
}

// RecorderPublicConfig is the public tracker-facing recorder configuration for a website.
type RecorderPublicConfig struct {
	Enabled           bool    `json:"enabled"`
	ReplayEnabled     bool    `json:"replayEnabled"`
	HeatmapEnabled    bool    `json:"heatmapEnabled"`
	SampleRate        float64 `json:"sampleRate"`
	HeatmapSampleRate float64 `json:"heatmapSampleRate"`
	MaskLevel         string  `json:"maskLevel"`
	MaxDuration       int     `json:"maxDuration"`
	BlockSelector     string  `json:"blockSelector,omitempty"`
}

// ReplayChunkInput carries a single session replay chunk to be persisted in session_replays.
type ReplayChunkInput struct {
	ReplayID   uuid.UUID `json:"replayId"`
	WebsiteID  uuid.UUID `json:"websiteId"`
	VisitID    uuid.UUID `json:"visitId"`
	SessionID  uuid.UUID `json:"sessionId"`
	ChunkIndex int       `json:"chunkIndex"`
	EventCount int       `json:"eventCount"`
	Events     []byte    `json:"events"`
	StartedAt  time.Time `json:"startedAt"`
	EndedAt    time.Time `json:"endedAt"`
	CreatedAt  time.Time `json:"createdAt"`
	Browser    string    `json:"browser,omitempty"`
	OS         string    `json:"os,omitempty"`
	Device     string    `json:"device,omitempty"`
	Country    string    `json:"country,omitempty"`
}

// ReplaySummary summarizes a recorded visit grouped across all replay chunks.
type ReplaySummary struct {
	ReplayID        uuid.UUID `json:"replayId"`
	VisitID         uuid.UUID `json:"visitId"`
	SessionID       uuid.UUID `json:"sessionId"`
	WebsiteID       uuid.UUID `json:"websiteId"`
	EventCount      int       `json:"eventCount"`
	ChunkCount      int       `json:"chunkCount"`
	DurationSeconds int64     `json:"durationSeconds"`
	StartedAt       time.Time `json:"startedAt"`
	EndedAt         time.Time `json:"endedAt"`
	Browser         string    `json:"browser"`
	OS              string    `json:"os"`
	Device          string    `json:"device"`
	Country         string    `json:"country"`
	EntryPage       string    `json:"entryPage"`
	IsSaved         bool      `json:"isSaved"`
	SavedName       string    `json:"savedName,omitempty"`
	SavedNotes      string    `json:"savedNotes,omitempty"`
}

// ReplayDetail pairs a ReplaySummary with its ordered, decompressed replay events.
type ReplayDetail struct {
	Summary ReplaySummary     `json:"summary"`
	Events  []json.RawMessage `json:"events"`
}

// SavedReplay represents a bookmarked session replay for a website visit.
type SavedReplay struct {
	ID        uuid.UUID  `json:"id"`
	WebsiteID uuid.UUID  `json:"websiteId"`
	VisitID   uuid.UUID  `json:"visitId"`
	SessionID uuid.UUID  `json:"sessionId"`
	UserID    *uuid.UUID `json:"userId,omitempty"`
	Name      string     `json:"name"`
	Notes     string     `json:"notes"`
	CreatedAt time.Time  `json:"createdAt"`
}

// ReplayListQuery filters and paginates listed session replays.
type ReplayListQuery struct {
	WebsiteID uuid.UUID
	StartAt   *time.Time
	EndAt     *time.Time
	Device    string
	SavedOnly bool
	Search    string
	Page      int
	PageSize  int
}

// ReplayListResult holds a paginated list of ReplaySummary records.
type ReplayListResult struct {
	Data     []ReplaySummary `json:"data"`
	Total    int             `json:"total"`
	Page     int             `json:"page"`
	PageSize int             `json:"pageSize"`
}

// HeatmapEventInput carries a single click or scroll heatmap event for batch persistence.
type HeatmapEventInput struct {
	HeatmapID uuid.UUID `json:"heatmapId"`
	WebsiteID uuid.UUID `json:"websiteId"`
	SessionID uuid.UUID `json:"sessionId"`
	VisitID   uuid.UUID `json:"visitId"`
	EventType int16     `json:"eventType"`
	URLPath   string    `json:"urlPath"`
	X         int       `json:"x"`
	Y         int       `json:"y"`
	ViewportW int       `json:"viewportW"`
	ViewportH int       `json:"viewportH"`
	ScrollPct int       `json:"scrollPct"`
	Selector  string    `json:"selector"`
	Device    string    `json:"device"`
	CreatedAt time.Time `json:"createdAt"`
}

// HeatmapBucket holds click density counts for a normalized 0..100 viewport coordinate bin.
type HeatmapBucket struct {
	XPct  int   `json:"xPct"`
	YPct  int   `json:"yPct"`
	Count int64 `json:"count"`
}

// HeatmapScrollBand holds scroll event counts within a percentage depth band.
type HeatmapScrollBand struct {
	Band  string `json:"band"`
	Count int64  `json:"count"`
}

// HeatmapSelectorCount holds click counts for a CSS selector.
type HeatmapSelectorCount struct {
	Selector string `json:"selector"`
	Count    int64  `json:"count"`
}

// HeatmapSummary aggregates click buckets, scroll depth bands, and top clicked selectors for a page.
type HeatmapSummary struct {
	URLPath      string                 `json:"urlPath"`
	TotalClicks  int64                  `json:"totalClicks"`
	TotalScrolls int64                  `json:"totalScrolls"`
	AvgScrollPct float64                `json:"avgScrollPct"`
	Buckets      []HeatmapBucket        `json:"buckets"`
	ScrollBands  []HeatmapScrollBand    `json:"scrollBands"`
	TopSelectors []HeatmapSelectorCount `json:"topSelectors"`
}

// HeatmapPageRow summarizes click and scroll heatmap totals per URL path.
type HeatmapPageRow struct {
	URLPath      string  `json:"urlPath"`
	Clicks       int64   `json:"clicks"`
	Scrolls      int64   `json:"scrolls"`
	AvgScrollPct float64 `json:"avgScrollPct"`
}

// ErrorFrame represents a single parsed stack frame on an error event.
type ErrorFrame struct {
	Function string `json:"function"`
	File     string `json:"file"`
	Line     int    `json:"line"`
	Col      int    `json:"col"`
	InApp    bool   `json:"inApp"`
}

// ErrorIssue represents a deduplicated error group for a website keyed by fingerprint.
type ErrorIssue struct {
	ID          uuid.UUID  `json:"id"`
	WebsiteID   uuid.UUID  `json:"websiteId"`
	Fingerprint string     `json:"fingerprint"`
	ErrorType   string     `json:"errorType"`
	Message     string     `json:"message"`
	SampleStack string     `json:"sampleStack"`
	Status      string     `json:"status"`
	FirstSeenAt time.Time  `json:"firstSeenAt"`
	LastSeenAt  time.Time  `json:"lastSeenAt"`
	Occurrences int        `json:"occurrences"`
	ResolvedAt  *time.Time `json:"resolvedAt,omitempty"`
	ResolvedBy  *uuid.UUID `json:"resolvedBy,omitempty"`
}

// ErrorEvent represents an individual captured error occurrence linked to an ErrorIssue.
type ErrorEvent struct {
	ID          uuid.UUID       `json:"id"`
	IssueID     uuid.UUID       `json:"issueId"`
	WebsiteID   uuid.UUID       `json:"websiteId"`
	SessionID   *uuid.UUID      `json:"sessionId,omitempty"`
	VisitID     *uuid.UUID      `json:"visitId,omitempty"`
	URLPath     string          `json:"urlPath"`
	Browser     string          `json:"browser"`
	OS          string          `json:"os"`
	Device      string          `json:"device"`
	Country     string          `json:"country"`
	Release     string          `json:"release"`
	Environment string          `json:"environment"`
	Severity    string          `json:"severity"`
	Message     string          `json:"message"`
	Frames      []ErrorFrame    `json:"frames"`
	Breadcrumbs json.RawMessage `json:"breadcrumbs"`
	Context     json.RawMessage `json:"context"`
	CreatedAt   time.Time       `json:"createdAt"`
}

// ErrorEventInput carries an incoming error report for issue upsert and event insertion.
type ErrorEventInput struct {
	EventID     uuid.UUID       `json:"eventId"`
	WebsiteID   uuid.UUID       `json:"websiteId"`
	Fingerprint string          `json:"fingerprint"`
	ErrorType   string          `json:"errorType"`
	Message     string          `json:"message"`
	SampleStack string          `json:"sampleStack"`
	SessionID   *uuid.UUID      `json:"sessionId,omitempty"`
	VisitID     *uuid.UUID      `json:"visitId,omitempty"`
	URLPath     string          `json:"urlPath"`
	Browser     string          `json:"browser"`
	OS          string          `json:"os"`
	Device      string          `json:"device"`
	Country     string          `json:"country"`
	Release     string          `json:"release"`
	Environment string          `json:"environment"`
	Severity    string          `json:"severity"`
	Frames      []ErrorFrame    `json:"frames"`
	Breadcrumbs json.RawMessage `json:"breadcrumbs"`
	Context     json.RawMessage `json:"context"`
	CreatedAt   time.Time       `json:"createdAt"`
}

// ErrorStats aggregates issue status counts, event counts, and affected sessions over a window.
type ErrorStats struct {
	TotalIssues      int64 `json:"totalIssues"`
	UnresolvedIssues int64 `json:"unresolvedIssues"`
	ResolvedIssues   int64 `json:"resolvedIssues"`
	IgnoredIssues    int64 `json:"ignoredIssues"`
	TotalEvents      int64 `json:"totalEvents"`
	AffectedSessions int64 `json:"affectedSessions"`
}

// ErrorListQuery filters and paginates error issues for a website.
type ErrorListQuery struct {
	WebsiteID uuid.UUID
	Status    string
	StartAt   *time.Time
	EndAt     *time.Time
	Search    string
	Page      int
	PageSize  int
}

// ErrorListResult holds a paginated list of ErrorIssue records.
type ErrorListResult struct {
	Data     []ErrorIssue `json:"data"`
	Total    int          `json:"total"`
	Page     int          `json:"page"`
	PageSize int          `json:"pageSize"`
}

// ErrorTimePoint represents a single bucketed error event count over time.
type ErrorTimePoint struct {
	T string `json:"t"`
	Y int64  `json:"y"`
}

// DeterministicIssueID derives a stable UUIDv5 identifier for a website's error fingerprint.
func DeterministicIssueID(websiteID uuid.UUID, fingerprint string) uuid.UUID {
	return uuid.NewSHA1(uuid.NameSpaceURL, []byte("fathom:error-issue:"+websiteID.String()+":"+fingerprint))
}
