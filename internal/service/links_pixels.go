package service

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"math/big"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/crueber/fathom/internal/domain"
	"github.com/crueber/fathom/internal/store"
	"github.com/google/uuid"
)

const (
	slugAlphabet      = "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789"
	defaultSlugLength = 12
)

var validSlugRegex = regexp.MustCompile(`^[a-zA-Z0-9_-]{3,100}$`)

var validEntityMetricTypes = map[string]bool{
	"channel":     true,
	"entry":       true,
	"exit":        true,
	"fullPath":    true,
	"referrer":    true,
	"domain":      true,
	"path":        true,
	"query":       true,
	"hostname":    true,
	"utmSource":   true,
	"utmMedium":   true,
	"utmCampaign": true,
	"utmContent":  true,
	"utmTerm":     true,
	"browser":     true,
	"os":          true,
	"device":      true,
	"screen":      true,
	"language":    true,
	"country":     true,
	"region":      true,
	"city":        true,
}

func (s *Service) requireLPBSStore() error {
	if s.lpbs == nil {
		return errors.New("link/pixel/board/share store unavailable")
	}
	return nil
}

// ValidateLinkURL validates a redirect target URL for short links.
func ValidateLinkURL(rawURL string) (string, error) {
	trimmed := strings.TrimSpace(rawURL)
	if trimmed == "" || len(trimmed) > 500 {
		return "", fmt.Errorf("%w: link URL must be 1..500 characters", domain.ErrValidation)
	}
	if strings.ContainsAny(trimmed, " \t\r\n") {
		return "", fmt.Errorf("%w: link URL must not contain whitespace", domain.ErrValidation)
	}
	parsed, err := url.Parse(trimmed)
	if err != nil {
		return "", fmt.Errorf("%w: invalid link URL: %v", domain.ErrValidation, err)
	}
	if parsed.Scheme != "http" && parsed.Scheme != "https" {
		return "", fmt.Errorf("%w: link URL scheme must be http or https", domain.ErrValidation)
	}
	if parsed.Host == "" || parsed.Hostname() == "" {
		return "", fmt.Errorf("%w: link URL host is required", domain.ErrValidation)
	}
	if parsed.User != nil {
		return "", fmt.Errorf("%w: link URL must not contain embedded credentials", domain.ErrValidation)
	}
	return trimmed, nil
}

func validateEntityName(kind, name string) (string, error) {
	trimmed := strings.TrimSpace(name)
	if trimmed == "" || len(trimmed) > 200 {
		return "", fmt.Errorf("%w: %s name must be 1..200 characters", domain.ErrValidation, kind)
	}
	return trimmed, nil
}

func validateSlug(slug string) (string, error) {
	trimmed := strings.TrimSpace(slug)
	if !validSlugRegex.MatchString(trimmed) {
		return "", fmt.Errorf("%w: slug must match ^[a-zA-Z0-9_-]{3,100}$", domain.ErrValidation)
	}
	return trimmed, nil
}

func generateRandomSlug(length int) (string, error) {
	if length <= 0 {
		length = defaultSlugLength
	}
	max := big.NewInt(int64(len(slugAlphabet)))
	buf := make([]byte, length)
	for i := 0; i < length; i++ {
		n, err := rand.Int(rand.Reader, max)
		if err != nil {
			return "", fmt.Errorf("generate random slug: %w", err)
		}
		buf[i] = slugAlphabet[n.Int64()]
	}
	return string(buf), nil
}

func validateOrGenerateSlug(slug string) (string, error) {
	trimmed := strings.TrimSpace(slug)
	if trimmed == "" {
		return generateRandomSlug(defaultSlugLength)
	}
	return validateSlug(trimmed)
}

type ownedAccess struct {
	workspaceType string
	teamName      string
	effectiveRole string
	canManage     bool
	canWrite      bool
}

func (s *Service) resolveOwnedAccess(ctx context.Context, p domain.Principal, userID, teamID *uuid.UUID) (ownedAccess, error) {
	if teamID != nil {
		ta, err := s.resolveTeamAccess(ctx, p, *teamID)
		if err != nil {
			return ownedAccess{}, err
		}
		effRole := string(ta.role)
		if !ta.isMember && IsAdmin(p) {
			effRole = string(domain.RoleAdmin)
		}
		return ownedAccess{
			workspaceType: "team",
			teamName:      ta.team.Name,
			effectiveRole: effRole,
			canManage:     ta.canManage,
			canWrite:      ta.canWrite,
		}, nil
	}

	if userID != nil && *userID == p.User.ID {
		isViewOnly := p.User.Role == domain.RoleViewOnly
		effRole := "owner"
		if isViewOnly {
			effRole = string(domain.TeamRoleViewOnly)
		}
		return ownedAccess{
			workspaceType: "personal",
			effectiveRole: effRole,
			canManage:     !isViewOnly,
			canWrite:      !isViewOnly,
		}, nil
	}
	if IsAdmin(p) {
		return ownedAccess{
			workspaceType: "personal",
			effectiveRole: string(domain.RoleAdmin),
			canManage:     true,
			canWrite:      true,
		}, nil
	}
	return ownedAccess{}, domain.ErrNotFound
}

func (s *Service) resolveCreateOwnership(ctx context.Context, p domain.Principal, teamID *uuid.UUID) (ownerUserID, ownerTeamID *uuid.UUID, err error) {
	if teamID != nil {
		if *teamID == uuid.Nil {
			return nil, nil, fmt.Errorf("%w: invalid teamId", domain.ErrValidation)
		}
		ta, err := s.resolveTeamAccess(ctx, p, *teamID)
		if err != nil {
			return nil, nil, err
		}
		if !ta.canWrite {
			return nil, nil, domain.ErrForbidden
		}
		tid := *teamID
		return nil, &tid, nil
	}
	if !CanCreatePersonalWebsite(p) {
		return nil, nil, domain.ErrForbidden
	}
	uid := p.User.ID
	return &uid, nil, nil
}

type linkAccess struct {
	link domain.Link
	ownedAccess
}

func (s *Service) resolveLinkAccess(ctx context.Context, p domain.Principal, linkID uuid.UUID) (linkAccess, error) {
	l, err := s.lpbs.GetLinkByID(ctx, linkID)
	if err != nil {
		return linkAccess{}, err
	}
	oa, err := s.resolveOwnedAccess(ctx, p, l.UserID, l.TeamID)
	if err != nil {
		return linkAccess{}, err
	}
	return linkAccess{link: l, ownedAccess: oa}, nil
}

type pixelAccess struct {
	pixel domain.Pixel
	ownedAccess
}

func (s *Service) resolvePixelAccess(ctx context.Context, p domain.Principal, pixelID uuid.UUID) (pixelAccess, error) {
	px, err := s.lpbs.GetPixelByID(ctx, pixelID)
	if err != nil {
		return pixelAccess{}, err
	}
	oa, err := s.resolveOwnedAccess(ctx, p, px.UserID, px.TeamID)
	if err != nil {
		return pixelAccess{}, err
	}
	return pixelAccess{pixel: px, ownedAccess: oa}, nil
}

func (s *Service) ensureOwnerActive(ctx context.Context, userID, teamID *uuid.UUID) error {
	if userID != nil {
		owner, err := s.store.GetUserByID(ctx, *userID)
		if err != nil {
			return err
		}
		if !owner.IsActive {
			return domain.ErrNotFound
		}
		return nil
	}
	if teamID != nil {
		if _, err := s.store.GetTeamByID(ctx, *teamID); err != nil {
			return err
		}
		return nil
	}
	return domain.ErrNotFound
}

// --- Links ---

// ListAccessibleLinks returns all short links visible to the principal with workspace context and permissions.
func (s *Service) ListAccessibleLinks(ctx context.Context, p domain.Principal) ([]domain.AccessibleLink, error) {
	if err := s.requireLPBSStore(); err != nil {
		return nil, err
	}
	items, err := s.lpbs.ListAccessibleLinks(ctx, p.User.ID, IsAdmin(p))
	if err != nil {
		return nil, err
	}
	if p.User.Role == domain.RoleViewOnly && !IsAdmin(p) {
		for i := range items {
			items[i].CanWrite = false
			items[i].CanManage = false
			items[i].EffectiveRole = string(domain.TeamRoleViewOnly)
		}
	}
	return items, nil
}

// ListTeamLinks returns all short links owned by teamID if the principal can access the team.
func (s *Service) ListTeamLinks(ctx context.Context, p domain.Principal, teamID uuid.UUID) ([]domain.Link, error) {
	if err := s.requireLPBSStore(); err != nil {
		return nil, err
	}
	if _, err := s.resolveTeamAccess(ctx, p, teamID); err != nil {
		return nil, err
	}
	return s.lpbs.ListTeamLinks(ctx, teamID)
}

// GetLink returns a short link with effective permissions, or domain.ErrNotFound when unauthorized.
func (s *Service) GetLink(ctx context.Context, p domain.Principal, linkID uuid.UUID) (domain.AccessibleLink, error) {
	if err := s.requireLPBSStore(); err != nil {
		return domain.AccessibleLink{}, err
	}
	la, err := s.resolveLinkAccess(ctx, p, linkID)
	if err != nil {
		return domain.AccessibleLink{}, err
	}
	return domain.AccessibleLink{
		Link:          la.link,
		WorkspaceType: la.workspaceType,
		TeamName:      la.teamName,
		EffectiveRole: la.effectiveRole,
		CanWrite:      la.canWrite,
		CanManage:     la.canManage,
	}, nil
}

// CreateLink creates a personal or team-owned tracked short link.
func (s *Service) CreateLink(ctx context.Context, p domain.Principal, name, targetURL, slug string, teamID *uuid.UUID) (domain.Link, error) {
	if err := s.requireLPBSStore(); err != nil {
		return domain.Link{}, err
	}
	cleanName, err := validateEntityName("link", name)
	if err != nil {
		return domain.Link{}, err
	}
	cleanURL, err := ValidateLinkURL(targetURL)
	if err != nil {
		return domain.Link{}, err
	}
	cleanSlug, err := validateOrGenerateSlug(slug)
	if err != nil {
		return domain.Link{}, err
	}
	uid, tid, err := s.resolveCreateOwnership(ctx, p, teamID)
	if err != nil {
		return domain.Link{}, err
	}
	now := s.now()
	return s.lpbs.CreateLink(ctx, domain.Link{
		ID:        uuid.New(),
		Name:      cleanName,
		URL:       cleanURL,
		Slug:      cleanSlug,
		UserID:    uid,
		TeamID:    tid,
		CreatedAt: now,
		UpdatedAt: now,
	})
}

// UpdateLink updates an existing short link's name, target URL, and slug when the caller has write permissions.
func (s *Service) UpdateLink(ctx context.Context, p domain.Principal, linkID uuid.UUID, name, targetURL, slug string) (domain.Link, error) {
	if err := s.requireLPBSStore(); err != nil {
		return domain.Link{}, err
	}
	la, err := s.resolveLinkAccess(ctx, p, linkID)
	if err != nil {
		return domain.Link{}, err
	}
	if !la.canWrite {
		return domain.Link{}, domain.ErrForbidden
	}
	cleanName, err := validateEntityName("link", name)
	if err != nil {
		return domain.Link{}, err
	}
	cleanURL, err := ValidateLinkURL(targetURL)
	if err != nil {
		return domain.Link{}, err
	}
	cleanSlug, err := validateSlug(slug)
	if err != nil {
		return domain.Link{}, err
	}
	la.link.Name = cleanName
	la.link.URL = cleanURL
	la.link.Slug = cleanSlug
	la.link.UpdatedAt = s.now()
	updated, err := s.lpbs.UpdateLink(ctx, la.link)
	if err != nil {
		return domain.Link{}, err
	}
	s.InvalidateShareScopeCache(linkID)
	return updated, nil
}

// DeleteLink removes a short link when the caller has manage permissions.
func (s *Service) DeleteLink(ctx context.Context, p domain.Principal, linkID uuid.UUID) error {
	if err := s.requireLPBSStore(); err != nil {
		return err
	}
	la, err := s.resolveLinkAccess(ctx, p, linkID)
	if err != nil {
		return err
	}
	if !la.canManage {
		return domain.ErrForbidden
	}
	if err := s.lpbs.DeleteLink(ctx, linkID); err != nil {
		return err
	}
	s.InvalidateShareScopeCache(linkID)
	return nil
}

// GetLinkBySlugPublic resolves a short link by slug for unauthenticated public redirects.
func (s *Service) GetLinkBySlugPublic(ctx context.Context, slug string) (domain.Link, error) {
	if err := s.requireLPBSStore(); err != nil {
		return domain.Link{}, err
	}
	trimmed := strings.TrimSpace(slug)
	if trimmed == "" {
		return domain.Link{}, domain.ErrNotFound
	}
	l, err := s.lpbs.GetLinkBySlugPublic(ctx, trimmed)
	if err != nil {
		return domain.Link{}, err
	}
	if err := s.ensureOwnerActive(ctx, l.UserID, l.TeamID); err != nil {
		return domain.Link{}, err
	}
	return l, nil
}

// RecordLinkEvent records a click event into link_events.
func (s *Service) RecordLinkEvent(ctx context.Context, hit domain.EntityHitEnvelope) error {
	if err := s.requireLPBSStore(); err != nil {
		return err
	}
	return s.lpbs.RecordLinkEvent(ctx, hit)
}

// GetLinkCharts returns 12-hour sparklines and hit totals for authorized links in ids.
func (s *Service) GetLinkCharts(ctx context.Context, p domain.Principal, ids []uuid.UUID, startAt, endAt time.Time, tz string) (map[uuid.UUID]domain.EntityListChart, error) {
	return s.getEntityCharts(ctx, p, store.EntityEventLink, ids, startAt, endAt, tz)
}

// GetLinkStats returns summary hit metrics paired with comparison-period stats for linkID.
func (s *Service) GetLinkStats(ctx context.Context, p domain.Principal, linkID uuid.UUID, startAt, endAt time.Time, compare string) (domain.StatsWithComparison, error) {
	if err := s.requireLPBSStore(); err != nil {
		return domain.StatsWithComparison{}, err
	}
	if _, err := s.resolveLinkAccess(ctx, p, linkID); err != nil {
		return domain.StatsWithComparison{}, err
	}
	return s.getEntityStatsWithCompare(ctx, store.EntityEventLink, linkID, startAt, endAt, compare)
}

// GetLinkPageviews returns time-bucketed hit and visitor series with optional comparison for linkID.
func (s *Service) GetLinkPageviews(ctx context.Context, p domain.Principal, linkID uuid.UUID, startAt, endAt time.Time, tz, unit, compare string) (domain.PageviewsSeries, error) {
	if err := s.requireLPBSStore(); err != nil {
		return domain.PageviewsSeries{}, err
	}
	if _, err := s.resolveLinkAccess(ctx, p, linkID); err != nil {
		return domain.PageviewsSeries{}, err
	}
	return s.getEntityPageviewsWithCompare(ctx, store.EntityEventLink, linkID, startAt, endAt, tz, unit, compare)
}

// GetLinkMetrics returns breakdown counts for metricType on linkID.
func (s *Service) GetLinkMetrics(ctx context.Context, p domain.Principal, linkID uuid.UUID, metricType string, startAt, endAt time.Time, limit, offset int) ([]domain.MetricRow, error) {
	if err := s.requireLPBSStore(); err != nil {
		return nil, err
	}
	if _, err := s.resolveLinkAccess(ctx, p, linkID); err != nil {
		return nil, err
	}
	return s.getEntityMetrics(ctx, store.EntityEventLink, linkID, metricType, startAt, endAt, limit, offset)
}

// GetLinkDateRange returns the earliest and latest event timestamps for linkID.
func (s *Service) GetLinkDateRange(ctx context.Context, p domain.Principal, linkID uuid.UUID) (domain.DateRange, error) {
	if err := s.requireLPBSStore(); err != nil {
		return domain.DateRange{}, err
	}
	if _, err := s.resolveLinkAccess(ctx, p, linkID); err != nil {
		return domain.DateRange{}, err
	}
	return s.lpbs.GetEntityDateRange(ctx, store.EntityEventLink, linkID)
}

// --- Pixels ---

// ListAccessiblePixels returns all tracking pixels visible to the principal with workspace context and permissions.
func (s *Service) ListAccessiblePixels(ctx context.Context, p domain.Principal) ([]domain.AccessiblePixel, error) {
	if err := s.requireLPBSStore(); err != nil {
		return nil, err
	}
	items, err := s.lpbs.ListAccessiblePixels(ctx, p.User.ID, IsAdmin(p))
	if err != nil {
		return nil, err
	}
	if p.User.Role == domain.RoleViewOnly && !IsAdmin(p) {
		for i := range items {
			items[i].CanWrite = false
			items[i].CanManage = false
			items[i].EffectiveRole = string(domain.TeamRoleViewOnly)
		}
	}
	return items, nil
}

// ListTeamPixels returns all tracking pixels owned by teamID if the principal can access the team.
func (s *Service) ListTeamPixels(ctx context.Context, p domain.Principal, teamID uuid.UUID) ([]domain.Pixel, error) {
	if err := s.requireLPBSStore(); err != nil {
		return nil, err
	}
	if _, err := s.resolveTeamAccess(ctx, p, teamID); err != nil {
		return nil, err
	}
	return s.lpbs.ListTeamPixels(ctx, teamID)
}

// GetPixel returns a tracking pixel with effective permissions, or domain.ErrNotFound when unauthorized.
func (s *Service) GetPixel(ctx context.Context, p domain.Principal, pixelID uuid.UUID) (domain.AccessiblePixel, error) {
	if err := s.requireLPBSStore(); err != nil {
		return domain.AccessiblePixel{}, err
	}
	pa, err := s.resolvePixelAccess(ctx, p, pixelID)
	if err != nil {
		return domain.AccessiblePixel{}, err
	}
	return domain.AccessiblePixel{
		Pixel:         pa.pixel,
		WorkspaceType: pa.workspaceType,
		TeamName:      pa.teamName,
		EffectiveRole: pa.effectiveRole,
		CanWrite:      pa.canWrite,
		CanManage:     pa.canManage,
	}, nil
}

// CreatePixel creates a personal or team-owned 1x1 tracking pixel.
func (s *Service) CreatePixel(ctx context.Context, p domain.Principal, name, slug string, teamID *uuid.UUID) (domain.Pixel, error) {
	if err := s.requireLPBSStore(); err != nil {
		return domain.Pixel{}, err
	}
	cleanName, err := validateEntityName("pixel", name)
	if err != nil {
		return domain.Pixel{}, err
	}
	cleanSlug, err := validateOrGenerateSlug(slug)
	if err != nil {
		return domain.Pixel{}, err
	}
	uid, tid, err := s.resolveCreateOwnership(ctx, p, teamID)
	if err != nil {
		return domain.Pixel{}, err
	}
	now := s.now()
	return s.lpbs.CreatePixel(ctx, domain.Pixel{
		ID:        uuid.New(),
		Name:      cleanName,
		Slug:      cleanSlug,
		UserID:    uid,
		TeamID:    tid,
		CreatedAt: now,
		UpdatedAt: now,
	})
}

// UpdatePixel updates an existing tracking pixel's name and slug when the caller has write permissions.
func (s *Service) UpdatePixel(ctx context.Context, p domain.Principal, pixelID uuid.UUID, name, slug string) (domain.Pixel, error) {
	if err := s.requireLPBSStore(); err != nil {
		return domain.Pixel{}, err
	}
	pa, err := s.resolvePixelAccess(ctx, p, pixelID)
	if err != nil {
		return domain.Pixel{}, err
	}
	if !pa.canWrite {
		return domain.Pixel{}, domain.ErrForbidden
	}
	cleanName, err := validateEntityName("pixel", name)
	if err != nil {
		return domain.Pixel{}, err
	}
	cleanSlug, err := validateSlug(slug)
	if err != nil {
		return domain.Pixel{}, err
	}
	pa.pixel.Name = cleanName
	pa.pixel.Slug = cleanSlug
	pa.pixel.UpdatedAt = s.now()
	updated, err := s.lpbs.UpdatePixel(ctx, pa.pixel)
	if err != nil {
		return domain.Pixel{}, err
	}
	s.InvalidateShareScopeCache(pixelID)
	return updated, nil
}

// DeletePixel removes a tracking pixel when the caller has manage permissions.
func (s *Service) DeletePixel(ctx context.Context, p domain.Principal, pixelID uuid.UUID) error {
	if err := s.requireLPBSStore(); err != nil {
		return err
	}
	pa, err := s.resolvePixelAccess(ctx, p, pixelID)
	if err != nil {
		return err
	}
	if !pa.canManage {
		return domain.ErrForbidden
	}
	if err := s.lpbs.DeletePixel(ctx, pixelID); err != nil {
		return err
	}
	s.InvalidateShareScopeCache(pixelID)
	return nil
}

// GetPixelBySlugPublic resolves a tracking pixel by slug for unauthenticated public pixel hits.
func (s *Service) GetPixelBySlugPublic(ctx context.Context, slug string) (domain.Pixel, error) {
	if err := s.requireLPBSStore(); err != nil {
		return domain.Pixel{}, err
	}
	trimmed := strings.TrimSpace(slug)
	if trimmed == "" {
		return domain.Pixel{}, domain.ErrNotFound
	}
	px, err := s.lpbs.GetPixelBySlugPublic(ctx, trimmed)
	if err != nil {
		return domain.Pixel{}, err
	}
	if err := s.ensureOwnerActive(ctx, px.UserID, px.TeamID); err != nil {
		return domain.Pixel{}, err
	}
	return px, nil
}

// RecordPixelEvent records an impression event into pixel_events.
func (s *Service) RecordPixelEvent(ctx context.Context, hit domain.EntityHitEnvelope) error {
	if err := s.requireLPBSStore(); err != nil {
		return err
	}
	return s.lpbs.RecordPixelEvent(ctx, hit)
}

// GetPixelCharts returns 12-hour sparklines and hit totals for authorized pixels in ids.
func (s *Service) GetPixelCharts(ctx context.Context, p domain.Principal, ids []uuid.UUID, startAt, endAt time.Time, tz string) (map[uuid.UUID]domain.EntityListChart, error) {
	return s.getEntityCharts(ctx, p, store.EntityEventPixel, ids, startAt, endAt, tz)
}

// GetPixelStats returns summary hit metrics paired with comparison-period stats for pixelID.
func (s *Service) GetPixelStats(ctx context.Context, p domain.Principal, pixelID uuid.UUID, startAt, endAt time.Time, compare string) (domain.StatsWithComparison, error) {
	if err := s.requireLPBSStore(); err != nil {
		return domain.StatsWithComparison{}, err
	}
	if _, err := s.resolvePixelAccess(ctx, p, pixelID); err != nil {
		return domain.StatsWithComparison{}, err
	}
	return s.getEntityStatsWithCompare(ctx, store.EntityEventPixel, pixelID, startAt, endAt, compare)
}

// GetPixelPageviews returns time-bucketed hit and visitor series with optional comparison for pixelID.
func (s *Service) GetPixelPageviews(ctx context.Context, p domain.Principal, pixelID uuid.UUID, startAt, endAt time.Time, tz, unit, compare string) (domain.PageviewsSeries, error) {
	if err := s.requireLPBSStore(); err != nil {
		return domain.PageviewsSeries{}, err
	}
	if _, err := s.resolvePixelAccess(ctx, p, pixelID); err != nil {
		return domain.PageviewsSeries{}, err
	}
	return s.getEntityPageviewsWithCompare(ctx, store.EntityEventPixel, pixelID, startAt, endAt, tz, unit, compare)
}

// GetPixelMetrics returns breakdown counts for metricType on pixelID.
func (s *Service) GetPixelMetrics(ctx context.Context, p domain.Principal, pixelID uuid.UUID, metricType string, startAt, endAt time.Time, limit, offset int) ([]domain.MetricRow, error) {
	if err := s.requireLPBSStore(); err != nil {
		return nil, err
	}
	if _, err := s.resolvePixelAccess(ctx, p, pixelID); err != nil {
		return nil, err
	}
	return s.getEntityMetrics(ctx, store.EntityEventPixel, pixelID, metricType, startAt, endAt, limit, offset)
}

// GetPixelDateRange returns the earliest and latest event timestamps for pixelID.
func (s *Service) GetPixelDateRange(ctx context.Context, p domain.Principal, pixelID uuid.UUID) (domain.DateRange, error) {
	if err := s.requireLPBSStore(); err != nil {
		return domain.DateRange{}, err
	}
	if _, err := s.resolvePixelAccess(ctx, p, pixelID); err != nil {
		return domain.DateRange{}, err
	}
	return s.lpbs.GetEntityDateRange(ctx, store.EntityEventPixel, pixelID)
}

// --- Shared Entity Analytics Helpers ---

func (s *Service) normalizeWindow(startAt, endAt time.Time, defaultSpan time.Duration) (time.Time, time.Time, error) {
	now := s.now()
	if startAt.IsZero() && endAt.IsZero() {
		endAt = now
		startAt = endAt.Add(-defaultSpan)
	} else if startAt.IsZero() {
		startAt = endAt.Add(-defaultSpan)
	} else if endAt.IsZero() {
		endAt = now
	}
	if endAt.Before(startAt) {
		return time.Time{}, time.Time{}, fmt.Errorf("%w: endAt must be >= startAt", domain.ErrValidation)
	}
	return startAt, endAt, nil
}

func (s *Service) getEntityCharts(
	ctx context.Context,
	p domain.Principal,
	kind store.EntityEventKind,
	ids []uuid.UUID,
	startAt, endAt time.Time,
	tz string,
) (map[uuid.UUID]domain.EntityListChart, error) {
	if err := s.requireLPBSStore(); err != nil {
		return nil, err
	}
	if len(ids) == 0 {
		return map[uuid.UUID]domain.EntityListChart{}, nil
	}

	uniqueIDs := make([]uuid.UUID, 0, len(ids))
	seen := make(map[uuid.UUID]struct{}, len(ids))
	for _, id := range ids {
		if id == uuid.Nil {
			return nil, fmt.Errorf("%w: entity id must not be nil", domain.ErrValidation)
		}
		if _, ok := seen[id]; ok {
			continue
		}
		seen[id] = struct{}{}
		switch kind {
		case store.EntityEventLink:
			if _, err := s.resolveLinkAccess(ctx, p, id); err != nil {
				return nil, err
			}
		case store.EntityEventPixel:
			if _, err := s.resolvePixelAccess(ctx, p, id); err != nil {
				return nil, err
			}
		}
		uniqueIDs = append(uniqueIDs, id)
	}

	startAt, endAt, err := s.normalizeWindow(startAt, endAt, 7*24*time.Hour)
	if err != nil {
		return nil, err
	}
	normTZ, _, err := validateServiceTimezone(tz)
	if err != nil {
		return nil, err
	}
	return s.lpbs.GetEntityListCharts(ctx, kind, uniqueIDs, startAt, endAt, normTZ)
}

func (s *Service) getEntityStatsWithCompare(
	ctx context.Context,
	kind store.EntityEventKind,
	entityID uuid.UUID,
	startAt, endAt time.Time,
	compare string,
) (domain.StatsWithComparison, error) {
	startAt, endAt, err := s.normalizeWindow(startAt, endAt, 24*time.Hour)
	if err != nil {
		return domain.StatsWithComparison{}, err
	}
	if compare == "" {
		compare = "prev"
	}
	if compare != "prev" && compare != "yoy" {
		return domain.StatsWithComparison{}, fmt.Errorf("%w: unsupported compare mode %q", domain.ErrValidation, compare)
	}

	current, err := s.lpbs.GetEntityStats(ctx, kind, entityID, startAt, endAt)
	if err != nil {
		return domain.StatsWithComparison{}, err
	}

	now := s.now()
	cmpStart, cmpEnd, ok := store.ComputeCompareRange(compare, startAt, endAt, &now)
	if !ok {
		return domain.StatsWithComparison{}, fmt.Errorf("%w: unsupported compare mode %q", domain.ErrValidation, compare)
	}

	var comparison domain.StatsSummary
	if !cmpEnd.Before(cmpStart) {
		comparison, err = s.lpbs.GetEntityStats(ctx, kind, entityID, cmpStart, cmpEnd)
		if err != nil {
			return domain.StatsWithComparison{}, err
		}
	}
	return domain.StatsWithComparison{
		StatsSummary: current,
		Comparison:   comparison,
	}, nil
}

func (s *Service) getEntityPageviewsWithCompare(
	ctx context.Context,
	kind store.EntityEventKind,
	entityID uuid.UUID,
	startAt, endAt time.Time,
	tz, unit, compare string,
) (domain.PageviewsSeries, error) {
	startAt, endAt, err := s.normalizeWindow(startAt, endAt, 24*time.Hour)
	if err != nil {
		return domain.PageviewsSeries{}, err
	}
	normTZ, _, err := validateServiceTimezone(tz)
	if err != nil {
		return domain.PageviewsSeries{}, err
	}
	if unit != "" && !isValidServiceUnit(unit) {
		return domain.PageviewsSeries{}, fmt.Errorf("%w: unsupported time unit %q", domain.ErrValidation, unit)
	}
	unit = store.ResolveUnit(startAt, endAt, unit)

	if compare != "" && compare != "prev" && compare != "yoy" {
		return domain.PageviewsSeries{}, fmt.Errorf("%w: unsupported compare mode %q", domain.ErrValidation, compare)
	}

	series, err := s.lpbs.GetEntityPageviewsSeries(ctx, kind, entityID, startAt, endAt, normTZ, unit)
	if err != nil {
		return domain.PageviewsSeries{}, err
	}

	if compare == "prev" || compare == "yoy" {
		now := s.now()
		cmpStart, cmpEnd, ok := store.ComputeCompareRange(compare, startAt, endAt, &now)
		if !ok {
			return domain.PageviewsSeries{}, fmt.Errorf("%w: unsupported compare mode %q", domain.ErrValidation, compare)
		}
		if cmpEnd.Before(cmpStart) {
			series.Compare = &domain.PageviewsSeries{
				Pageviews: []domain.SeriesPoint{},
				Sessions:  []domain.SeriesPoint{},
				StartDate: cmpStart,
				EndDate:   cmpEnd,
			}
			return series, nil
		}
		cmpSeries, err := s.lpbs.GetEntityPageviewsSeries(ctx, kind, entityID, cmpStart, cmpEnd, normTZ, unit)
		if err != nil {
			return domain.PageviewsSeries{}, err
		}
		series.Compare = &cmpSeries
	}
	return series, nil
}

func (s *Service) getEntityMetrics(
	ctx context.Context,
	kind store.EntityEventKind,
	entityID uuid.UUID,
	metricType string,
	startAt, endAt time.Time,
	limit, offset int,
) ([]domain.MetricRow, error) {
	if !validEntityMetricTypes[metricType] {
		return nil, fmt.Errorf("%w: unsupported entity metric type %q", domain.ErrValidation, metricType)
	}
	startAt, endAt, err := s.normalizeWindow(startAt, endAt, 24*time.Hour)
	if err != nil {
		return nil, err
	}
	return s.lpbs.GetEntityMetrics(ctx, kind, entityID, metricType, startAt, endAt, limit, offset)
}
