package service

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"sync"
	"time"

	fCrypto "github.com/crueber/fathom/internal/crypto"
	"github.com/crueber/fathom/internal/domain"
	"github.com/crueber/fathom/internal/store"
	"github.com/google/uuid"
)

const (
	shareScopeCacheTTL        = 15 * time.Second
	shareScopeCacheMaxEntries = 4096
	maxSharedWindowSpan       = 366 * 24 * time.Hour
)

var sharedMinDateBound = time.Date(2000, 1, 1, 0, 0, 0, 0, time.UTC)

type shareScopeCacheEntry struct {
	share     domain.Share
	payload   domain.ShareTokenPayload
	expiresAt time.Time
}

type shareScopeCache struct {
	mu      sync.RWMutex
	entries map[uuid.UUID]shareScopeCacheEntry
}

func cloneCachedShare(sh domain.Share) domain.Share {
	sh.WebsiteID = cloneUUIDPtr(sh.WebsiteID)
	sh.LinkID = cloneUUIDPtr(sh.LinkID)
	sh.PixelID = cloneUUIDPtr(sh.PixelID)
	sh.BoardID = cloneUUIDPtr(sh.BoardID)
	sh.Parameters.AllowFilter = cloneBoolPtr(sh.Parameters.AllowFilter)
	if sh.Parameters.Sections != nil {
		secs := make(map[string]bool, len(sh.Parameters.Sections))
		for k, v := range sh.Parameters.Sections {
			secs[k] = v
		}
		sh.Parameters.Sections = secs
	}
	return sh
}

func cloneCachedShareTokenPayload(p domain.ShareTokenPayload) domain.ShareTokenPayload {
	p.WebsiteIDs = slices.Clone(p.WebsiteIDs)
	p.LinkIDs = slices.Clone(p.LinkIDs)
	p.PixelIDs = slices.Clone(p.PixelIDs)
	p.BoardID = cloneUUIDPtr(p.BoardID)
	p.Parameters.AllowFilter = cloneBoolPtr(p.Parameters.AllowFilter)
	if p.Parameters.Sections != nil {
		secs := make(map[string]bool, len(p.Parameters.Sections))
		for k, v := range p.Parameters.Sections {
			secs[k] = v
		}
		p.Parameters.Sections = secs
	}
	return p
}

func (c *shareScopeCache) get(shareID uuid.UUID, now time.Time) (domain.Share, domain.ShareTokenPayload, bool) {
	c.mu.RLock()
	defer c.mu.RUnlock()
	if c.entries == nil {
		return domain.Share{}, domain.ShareTokenPayload{}, false
	}
	entry, ok := c.entries[shareID]
	if !ok || !now.Before(entry.expiresAt) {
		return domain.Share{}, domain.ShareTokenPayload{}, false
	}
	return cloneCachedShare(entry.share), cloneCachedShareTokenPayload(entry.payload), true
}

func (c *shareScopeCache) set(shareID uuid.UUID, sh domain.Share, payload domain.ShareTokenPayload, now time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.entries == nil {
		c.entries = make(map[uuid.UUID]shareScopeCacheEntry)
	}
	if _, exists := c.entries[shareID]; !exists && len(c.entries) >= shareScopeCacheMaxEntries {
		for k, e := range c.entries {
			if !now.Before(e.expiresAt) {
				delete(c.entries, k)
			}
		}
		if len(c.entries) >= shareScopeCacheMaxEntries {
			var oldestKey uuid.UUID
			var oldestExp time.Time
			first := true
			for k, e := range c.entries {
				if first || e.expiresAt.Before(oldestExp) {
					oldestKey = k
					oldestExp = e.expiresAt
					first = false
				}
			}
			if !first {
				delete(c.entries, oldestKey)
			}
		}
	}
	c.entries[shareID] = shareScopeCacheEntry{
		share:     cloneCachedShare(sh),
		payload:   cloneCachedShareTokenPayload(payload),
		expiresAt: now.Add(shareScopeCacheTTL),
	}
}

// InvalidateShareScopeCache evicts cached public share verification entries.
// When no IDs are provided, the entire cache is cleared; otherwise any entry matching
// a share ID, target entity ID, or scoped board entity ID is evicted.
func (s *Service) InvalidateShareScopeCache(ids ...uuid.UUID) {
	s.shareScopeCache.mu.Lock()
	defer s.shareScopeCache.mu.Unlock()
	if s.shareScopeCache.entries == nil {
		return
	}
	if len(ids) == 0 {
		s.shareScopeCache.entries = nil
		return
	}
	targets := make(map[uuid.UUID]struct{}, len(ids))
	for _, id := range ids {
		if id != uuid.Nil {
			targets[id] = struct{}{}
		}
	}
	if len(targets) == 0 {
		return
	}
	for shareID, entry := range s.shareScopeCache.entries {
		if _, ok := targets[shareID]; ok {
			delete(s.shareScopeCache.entries, shareID)
			continue
		}
		if _, ok := targets[entry.share.EntityID]; ok {
			delete(s.shareScopeCache.entries, shareID)
			continue
		}
		if entry.payload.BoardID != nil {
			if _, ok := targets[*entry.payload.BoardID]; ok {
				delete(s.shareScopeCache.entries, shareID)
				continue
			}
		}
		matched := false
		for _, id := range entry.payload.WebsiteIDs {
			if _, ok := targets[id]; ok {
				matched = true
				break
			}
		}
		if !matched {
			for _, id := range entry.payload.LinkIDs {
				if _, ok := targets[id]; ok {
					matched = true
					break
				}
			}
		}
		if !matched {
			for _, id := range entry.payload.PixelIDs {
				if _, ok := targets[id]; ok {
					matched = true
					break
				}
			}
		}
		if matched {
			delete(s.shareScopeCache.entries, shareID)
		}
	}
}

var (
	fallbackShareSecretOnce sync.Once
	fallbackShareSecret     []byte
)

func (s *Service) shareSigningKey() []byte {
	if secret := strings.TrimSpace(s.cfg.AppSecret); secret != "" {
		key, err := fCrypto.DeriveHMACKey(secret, "fathom-share-v1")
		if err != nil {
			panic("derive share signing key: " + err.Error())
		}
		return key
	}
	fallbackShareSecretOnce.Do(func() {
		buf := make([]byte, 32)
		if _, err := io.ReadFull(rand.Reader, buf); err != nil {
			panic("crypto/rand failed generating ephemeral share signing key: " + err.Error())
		}
		fallbackShareSecret = buf
	})
	return fallbackShareSecret
}

func computeShareHMAC(key []byte, payloadB64 string) string {
	mac := hmac.New(sha256.New, key)
	mac.Write([]byte("fathom-share-v1:"))
	mac.Write([]byte(payloadB64))
	return base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
}

func signShareToken(key []byte, payload domain.ShareTokenPayload) (string, error) {
	raw, err := json.Marshal(payload)
	if err != nil {
		return "", fmt.Errorf("marshal share token payload: %w", err)
	}
	payloadB64 := base64.RawURLEncoding.EncodeToString(raw)
	sigB64 := computeShareHMAC(key, payloadB64)
	return payloadB64 + "." + sigB64, nil
}

func verifyShareTokenSignature(key []byte, tokenStr string) (domain.ShareTokenPayload, error) {
	parts := strings.Split(strings.TrimSpace(tokenStr), ".")
	if len(parts) != 2 || parts[0] == "" || parts[1] == "" {
		return domain.ShareTokenPayload{}, fmt.Errorf("%w: malformed share token", domain.ErrUnauthorized)
	}
	expectedSig := computeShareHMAC(key, parts[0])
	if !hmac.Equal([]byte(parts[1]), []byte(expectedSig)) {
		return domain.ShareTokenPayload{}, fmt.Errorf("%w: invalid share token signature", domain.ErrUnauthorized)
	}
	raw, err := base64.RawURLEncoding.DecodeString(parts[0])
	if err != nil {
		return domain.ShareTokenPayload{}, fmt.Errorf("%w: invalid share token encoding", domain.ErrUnauthorized)
	}
	var payload domain.ShareTokenPayload
	if err := json.Unmarshal(raw, &payload); err != nil {
		return domain.ShareTokenPayload{}, fmt.Errorf("%w: invalid share token payload", domain.ErrUnauthorized)
	}
	return payload, nil
}

type boardAccess struct {
	board domain.Board
	ownedAccess
}

func (s *Service) resolveBoardAccess(ctx context.Context, p domain.Principal, boardID uuid.UUID) (boardAccess, error) {
	b, err := s.lpbs.GetBoardByID(ctx, boardID)
	if err != nil {
		return boardAccess{}, err
	}
	oa, err := s.resolveOwnedAccess(ctx, p, b.UserID, b.TeamID)
	if err != nil {
		return boardAccess{}, err
	}
	return boardAccess{board: b, ownedAccess: oa}, nil
}

func normalizeServiceBoardParameters(p domain.BoardParameters) domain.BoardParameters {
	if p.Rows == nil {
		p.Rows = []domain.BoardRow{}
	}
	for i := range p.Rows {
		if p.Rows[i].Columns == nil {
			p.Rows[i].Columns = []domain.BoardColumn{}
		}
	}
	return p
}

func validateBoardDescription(description string) (string, error) {
	trimmed := strings.TrimSpace(description)
	if len(trimmed) > 500 {
		return "", fmt.Errorf("%w: board description must be <= 500 characters", domain.ErrValidation)
	}
	return trimmed, nil
}

func (s *Service) checkWebsiteBoardEntity(ctx context.Context, p domain.Principal, id uuid.UUID, requireManage bool) error {
	wa, err := s.resolveWebsiteAccess(ctx, p, id)
	if err != nil {
		return err
	}
	if requireManage && !wa.canManage {
		return domain.ErrForbidden
	}
	return nil
}

func (s *Service) checkLinkBoardEntity(ctx context.Context, p domain.Principal, id uuid.UUID, requireManage bool) error {
	la, err := s.resolveLinkAccess(ctx, p, id)
	if err != nil {
		return err
	}
	if requireManage && !la.canManage {
		return domain.ErrForbidden
	}
	return nil
}

func (s *Service) checkPixelBoardEntity(ctx context.Context, p domain.Principal, id uuid.UUID, requireManage bool) error {
	pa, err := s.resolvePixelAccess(ctx, p, id)
	if err != nil {
		return err
	}
	if requireManage && !pa.canManage {
		return domain.ErrForbidden
	}
	return nil
}

func (s *Service) validateComponentEntityAccess(ctx context.Context, p domain.Principal, boardType string, comp *domain.BoardComponent, requireManage bool) error {
	if comp == nil {
		return nil
	}
	if comp.WebsiteID != nil {
		if *comp.WebsiteID == uuid.Nil {
			return fmt.Errorf("%w: component websiteId must not be nil", domain.ErrValidation)
		}
		if err := s.checkWebsiteBoardEntity(ctx, p, *comp.WebsiteID, requireManage); err != nil {
			return err
		}
	}

	entityType := strings.TrimSpace(comp.EntityType)
	if entityType != "" && entityType != "website" && entityType != "link" && entityType != "pixel" {
		return fmt.Errorf("%w: unsupported component entityType %q", domain.ErrValidation, comp.EntityType)
	}

	if comp.EntityID == nil {
		return nil
	}
	if *comp.EntityID == uuid.Nil {
		return fmt.Errorf("%w: component entityId must not be nil", domain.ErrValidation)
	}

	targetType := entityType
	if targetType == "" {
		switch boardType {
		case domain.BoardTypeWebsite:
			targetType = "website"
		case domain.BoardTypeLink:
			targetType = "link"
		case domain.BoardTypePixel:
			targetType = "pixel"
		default:
			if comp.WebsiteID != nil {
				targetType = "website"
			}
		}
	}

	switch targetType {
	case "website":
		return s.checkWebsiteBoardEntity(ctx, p, *comp.EntityID, requireManage)
	case "link":
		return s.checkLinkBoardEntity(ctx, p, *comp.EntityID, requireManage)
	case "pixel":
		return s.checkPixelBoardEntity(ctx, p, *comp.EntityID, requireManage)
	default:
		if err := s.checkWebsiteBoardEntity(ctx, p, *comp.EntityID, requireManage); err == nil {
			return nil
		} else if !errors.Is(err, domain.ErrNotFound) {
			return err
		}
		if err := s.checkLinkBoardEntity(ctx, p, *comp.EntityID, requireManage); err == nil {
			return nil
		} else if !errors.Is(err, domain.ErrNotFound) {
			return err
		}
		return s.checkPixelBoardEntity(ctx, p, *comp.EntityID, requireManage)
	}
}

func (s *Service) validateBoardParametersWithMode(ctx context.Context, p domain.Principal, boardType string, params domain.BoardParameters, requireManage bool) (domain.BoardParameters, error) {
	if err := domain.ValidateBoardParametersShape(params); err != nil {
		return domain.BoardParameters{}, err
	}
	if params.WebsiteID != nil {
		if *params.WebsiteID == uuid.Nil {
			return domain.BoardParameters{}, fmt.Errorf("%w: websiteId must not be nil", domain.ErrValidation)
		}
		if err := s.checkWebsiteBoardEntity(ctx, p, *params.WebsiteID, requireManage); err != nil {
			return domain.BoardParameters{}, err
		}
	}
	if params.PixelID != nil {
		if *params.PixelID == uuid.Nil {
			return domain.BoardParameters{}, fmt.Errorf("%w: pixelId must not be nil", domain.ErrValidation)
		}
		if err := s.checkPixelBoardEntity(ctx, p, *params.PixelID, requireManage); err != nil {
			return domain.BoardParameters{}, err
		}
	}
	if params.LinkID != nil {
		if *params.LinkID == uuid.Nil {
			return domain.BoardParameters{}, fmt.Errorf("%w: linkId must not be nil", domain.ErrValidation)
		}
		if err := s.checkLinkBoardEntity(ctx, p, *params.LinkID, requireManage); err != nil {
			return domain.BoardParameters{}, err
		}
	}

	for _, row := range params.Rows {
		for _, col := range row.Columns {
			if err := s.validateComponentEntityAccess(ctx, p, boardType, col.Component, requireManage); err != nil {
				return domain.BoardParameters{}, err
			}
		}
	}
	return normalizeServiceBoardParameters(params), nil
}

func (s *Service) validateBoardParametersAccess(ctx context.Context, p domain.Principal, boardType string, params domain.BoardParameters) (domain.BoardParameters, error) {
	return s.validateBoardParametersWithMode(ctx, p, boardType, params, false)
}

func (s *Service) validateBoardEntitiesManageable(ctx context.Context, p domain.Principal, board domain.Board) error {
	_, err := s.validateBoardParametersWithMode(ctx, p, board.Type, board.Parameters, true)
	return err
}

// --- Boards & Dashboard ---

// ListAccessibleBoards returns all boards visible to the principal with workspace context and permissions.
func (s *Service) ListAccessibleBoards(ctx context.Context, p domain.Principal) ([]domain.AccessibleBoard, error) {
	if err := s.requireLPBSStore(); err != nil {
		return nil, err
	}
	items, err := s.lpbs.ListAccessibleBoards(ctx, p.User.ID, IsAdmin(p))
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

// ListTeamBoards returns all boards owned by teamID if the principal can access the team.
func (s *Service) ListTeamBoards(ctx context.Context, p domain.Principal, teamID uuid.UUID) ([]domain.Board, error) {
	if err := s.requireLPBSStore(); err != nil {
		return nil, err
	}
	if _, err := s.resolveTeamAccess(ctx, p, teamID); err != nil {
		return nil, err
	}
	return s.lpbs.ListTeamBoards(ctx, teamID)
}

// GetBoard returns a board with effective permissions, or domain.ErrNotFound when unauthorized.
func (s *Service) GetBoard(ctx context.Context, p domain.Principal, boardID uuid.UUID) (domain.AccessibleBoard, error) {
	if err := s.requireLPBSStore(); err != nil {
		return domain.AccessibleBoard{}, err
	}
	ba, err := s.resolveBoardAccess(ctx, p, boardID)
	if err != nil {
		return domain.AccessibleBoard{}, err
	}
	return domain.AccessibleBoard{
		Board:         ba.board,
		WorkspaceType: ba.workspaceType,
		TeamName:      ba.teamName,
		EffectiveRole: ba.effectiveRole,
		CanWrite:      ba.canWrite,
		CanManage:     ba.canManage,
	}, nil
}

// CreateBoard creates a personal or team-owned analytics board after verifying referenced entities.
func (s *Service) CreateBoard(ctx context.Context, p domain.Principal, boardType, name, description string, params domain.BoardParameters, teamID *uuid.UUID) (domain.Board, error) {
	if err := s.requireLPBSStore(); err != nil {
		return domain.Board{}, err
	}
	if boardType == "" {
		boardType = domain.BoardTypeMixed
	}
	if !domain.IsValidBoardType(boardType) {
		return domain.Board{}, fmt.Errorf("%w: invalid board type %q", domain.ErrValidation, boardType)
	}
	if boardType == domain.BoardTypeDashboard && teamID != nil {
		return domain.Board{}, fmt.Errorf("%w: dashboard boards must be personal", domain.ErrValidation)
	}
	cleanName, err := validateEntityName("board", name)
	if err != nil {
		return domain.Board{}, err
	}
	cleanDesc, err := validateBoardDescription(description)
	if err != nil {
		return domain.Board{}, err
	}
	uid, tid, err := s.resolveCreateOwnership(ctx, p, teamID)
	if err != nil {
		return domain.Board{}, err
	}
	cleanParams, err := s.validateBoardParametersAccess(ctx, p, boardType, params)
	if err != nil {
		return domain.Board{}, err
	}
	now := s.now()
	return s.lpbs.CreateBoard(ctx, domain.Board{
		ID:          uuid.New(),
		Type:        boardType,
		Name:        cleanName,
		Description: cleanDesc,
		Parameters:  cleanParams,
		UserID:      uid,
		TeamID:      tid,
		CreatedAt:   now,
		UpdatedAt:   now,
	})
}

// UpdateBoard updates an existing board's name, description, and layout when the caller has write permissions.
func (s *Service) UpdateBoard(ctx context.Context, p domain.Principal, boardID uuid.UUID, name, description string, params domain.BoardParameters) (domain.Board, error) {
	if err := s.requireLPBSStore(); err != nil {
		return domain.Board{}, err
	}
	ba, err := s.resolveBoardAccess(ctx, p, boardID)
	if err != nil {
		return domain.Board{}, err
	}
	if !ba.canWrite {
		return domain.Board{}, domain.ErrForbidden
	}
	cleanName, err := validateEntityName("board", name)
	if err != nil {
		return domain.Board{}, err
	}
	cleanDesc, err := validateBoardDescription(description)
	if err != nil {
		return domain.Board{}, err
	}
	cleanParams, err := s.validateBoardParametersAccess(ctx, p, ba.board.Type, params)
	if err != nil {
		return domain.Board{}, err
	}
	ba.board.Name = cleanName
	ba.board.Description = cleanDesc
	ba.board.Parameters = cleanParams
	ba.board.UpdatedAt = s.now()
	updated, err := s.lpbs.UpdateBoard(ctx, ba.board)
	if err != nil {
		return domain.Board{}, err
	}
	s.InvalidateShareScopeCache(boardID)
	return updated, nil
}

// CloneBoard duplicates an accessible non-dashboard board into a personal or team workspace.
func (s *Service) CloneBoard(ctx context.Context, p domain.Principal, boardID uuid.UUID, name, description string, params *domain.BoardParameters, teamID *uuid.UUID) (domain.Board, error) {
	if err := s.requireLPBSStore(); err != nil {
		return domain.Board{}, err
	}
	ba, err := s.resolveBoardAccess(ctx, p, boardID)
	if err != nil {
		return domain.Board{}, err
	}
	if ba.board.Type == domain.BoardTypeDashboard {
		return domain.Board{}, fmt.Errorf("%w: dashboard boards cannot be cloned", domain.ErrValidation)
	}

	targetName := strings.TrimSpace(name)
	if targetName == "" {
		targetName = ba.board.Name + " (Copy)"
		if len(targetName) > 200 {
			targetName = targetName[:200]
		}
	}
	cleanName, err := validateEntityName("board", targetName)
	if err != nil {
		return domain.Board{}, err
	}

	targetDesc := description
	if strings.TrimSpace(targetDesc) == "" {
		targetDesc = ba.board.Description
	}
	cleanDesc, err := validateBoardDescription(targetDesc)
	if err != nil {
		return domain.Board{}, err
	}

	uid, tid, err := s.resolveCreateOwnership(ctx, p, teamID)
	if err != nil {
		return domain.Board{}, err
	}
	if ba.board.TeamID != nil && (tid == nil || *tid != *ba.board.TeamID) && !ba.canManage {
		return domain.Board{}, domain.ErrForbidden
	}

	targetParams := ba.board.Parameters
	if params != nil {
		targetParams = *params
	}
	cleanParams, err := s.validateBoardParametersAccess(ctx, p, ba.board.Type, targetParams)
	if err != nil {
		return domain.Board{}, err
	}

	now := s.now()
	return s.lpbs.CreateBoard(ctx, domain.Board{
		ID:          uuid.New(),
		Type:        ba.board.Type,
		Name:        cleanName,
		Description: cleanDesc,
		Parameters:  cleanParams,
		UserID:      uid,
		TeamID:      tid,
		CreatedAt:   now,
		UpdatedAt:   now,
	})
}

// DeleteBoard removes a board when the caller has manage permissions.
func (s *Service) DeleteBoard(ctx context.Context, p domain.Principal, boardID uuid.UUID) error {
	if err := s.requireLPBSStore(); err != nil {
		return err
	}
	ba, err := s.resolveBoardAccess(ctx, p, boardID)
	if err != nil {
		return err
	}
	if !ba.canManage {
		return domain.ErrForbidden
	}
	if err := s.lpbs.DeleteBoard(ctx, boardID); err != nil {
		return err
	}
	s.InvalidateShareScopeCache(boardID)
	return nil
}

// GetDashboard returns the user's saved home dashboard (if present) and portfolio summary across accessible resources.
func (s *Service) GetDashboard(ctx context.Context, p domain.Principal, startAt, endAt time.Time) (*domain.Board, domain.DashboardSummary, error) {
	if err := s.requireLPBSStore(); err != nil {
		return nil, domain.DashboardSummary{}, err
	}
	startAt, endAt, err := s.normalizeWindow(startAt, endAt, 24*time.Hour)
	if err != nil {
		return nil, domain.DashboardSummary{}, err
	}

	var dashPtr *domain.Board
	dash, err := s.lpbs.GetDashboardByUserID(ctx, p.User.ID)
	if err == nil {
		dashPtr = &dash
	} else if !errors.Is(err, domain.ErrNotFound) {
		return nil, domain.DashboardSummary{}, err
	}

	websites, err := s.ListAccessibleWebsites(ctx, p)
	if err != nil {
		return nil, domain.DashboardSummary{}, err
	}
	links, err := s.ListAccessibleLinks(ctx, p)
	if err != nil {
		return nil, domain.DashboardSummary{}, err
	}
	pixels, err := s.ListAccessiblePixels(ctx, p)
	if err != nil {
		return nil, domain.DashboardSummary{}, err
	}
	boards, err := s.ListAccessibleBoards(ctx, p)
	if err != nil {
		return nil, domain.DashboardSummary{}, err
	}
	boardsCount := 0
	for _, b := range boards {
		if b.Type != domain.BoardTypeDashboard {
			boardsCount++
		}
	}

	now := s.now()
	activeSinceBase := now.Add(-5 * time.Minute)
	portfolio := make([]domain.DashboardPortfolioItem, 0, len(websites))
	var totalPageviews, totalVisitors, activeNow int64

	for _, w := range websites {
		var stats domain.StatsSummary
		var active int64
		if s.analytics != nil {
			wStart := startAt
			if w.Website.ResetAt != nil && wStart.Before(*w.Website.ResetAt) {
				wStart = *w.Website.ResetAt
			}
			if !endAt.Before(wStart) {
				stats, err = s.analytics.GetWebsiteStats(ctx, store.AnalyticsFilter{
					WebsiteID: w.Website.ID,
					StartAt:   wStart,
					EndAt:     endAt,
				})
				if err != nil {
					return nil, domain.DashboardSummary{}, err
				}
			}

			since := activeSinceBase
			if w.Website.ResetAt != nil && since.Before(*w.Website.ResetAt) {
				since = *w.Website.ResetAt
			}
			active, err = s.analytics.GetActiveVisitors(ctx, w.Website.ID, since)
			if err != nil {
				return nil, domain.DashboardSummary{}, err
			}
		}
		totalPageviews += stats.Pageviews
		totalVisitors += stats.Visitors
		activeNow += active
		portfolio = append(portfolio, domain.DashboardPortfolioItem{
			Website: w,
			Stats:   stats,
			Active:  active,
		})
	}

	summary := domain.DashboardSummary{
		WebsitesCount:  len(websites),
		LinksCount:     len(links),
		PixelsCount:    len(pixels),
		BoardsCount:    boardsCount,
		TotalPageviews: totalPageviews,
		TotalVisitors:  totalVisitors,
		ActiveNow:      activeNow,
		Portfolio:      portfolio,
	}
	return dashPtr, summary, nil
}

// SaveDashboard creates or updates the principal's personal home dashboard board.
func (s *Service) SaveDashboard(ctx context.Context, p domain.Principal, name, description string, params domain.BoardParameters) (domain.Board, error) {
	if err := s.requireLPBSStore(); err != nil {
		return domain.Board{}, err
	}
	if !CanCreatePersonalWebsite(p) {
		return domain.Board{}, domain.ErrForbidden
	}
	cleanName := strings.TrimSpace(name)
	if cleanName == "" {
		cleanName = "Dashboard"
	}
	cleanName, err := validateEntityName("board", cleanName)
	if err != nil {
		return domain.Board{}, err
	}
	cleanDesc, err := validateBoardDescription(description)
	if err != nil {
		return domain.Board{}, err
	}
	cleanParams, err := s.validateBoardParametersAccess(ctx, p, domain.BoardTypeDashboard, params)
	if err != nil {
		return domain.Board{}, err
	}

	uid := p.User.ID
	now := s.now()
	return s.lpbs.UpsertDashboard(ctx, p.User.ID, domain.Board{
		ID:          uuid.New(),
		Type:        domain.BoardTypeDashboard,
		Name:        cleanName,
		Description: cleanDesc,
		Parameters:  cleanParams,
		UserID:      &uid,
		CreatedAt:   now,
		UpdatedAt:   now,
	})
}

// --- Shares & Public Access ---

func (s *Service) resolveShareEntityAccess(ctx context.Context, p domain.Principal, entityType domain.ShareEntityType, entityID uuid.UUID) (canWrite, canManage bool, err error) {
	switch entityType {
	case domain.ShareEntityWebsite:
		wa, err := s.resolveWebsiteAccess(ctx, p, entityID)
		if err != nil {
			return false, false, err
		}
		return wa.canWrite, wa.canManage, nil
	case domain.ShareEntityLink:
		la, err := s.resolveLinkAccess(ctx, p, entityID)
		if err != nil {
			return false, false, err
		}
		return la.canWrite, la.canManage, nil
	case domain.ShareEntityPixel:
		pa, err := s.resolvePixelAccess(ctx, p, entityID)
		if err != nil {
			return false, false, err
		}
		return pa.canWrite, pa.canManage, nil
	case domain.ShareEntityBoard:
		ba, err := s.resolveBoardAccess(ctx, p, entityID)
		if err != nil {
			return false, false, err
		}
		return ba.canWrite, ba.canManage, nil
	default:
		return false, false, fmt.Errorf("%w: invalid share entityType %q", domain.ErrValidation, entityType)
	}
}

func validateServiceShareParameters(params domain.ShareParameters) (domain.ShareParameters, error) {
	if params.Theme != "" && params.Theme != "light" && params.Theme != "dark" {
		return domain.ShareParameters{}, fmt.Errorf("%w: invalid share theme %q", domain.ErrValidation, params.Theme)
	}
	if len(params.Sections) > domain.MaxShareSectionsKeys {
		return domain.ShareParameters{}, fmt.Errorf("%w: share sections exceed maximum of %d keys", domain.ErrValidation, domain.MaxShareSectionsKeys)
	}
	if params.Sections != nil {
		secs := make(map[string]bool, len(params.Sections))
		for k, v := range params.Sections {
			if !domain.IsValidWebsiteShareSection(k) {
				return domain.ShareParameters{}, fmt.Errorf("%w: invalid share section %q", domain.ErrValidation, k)
			}
			secs[k] = v
		}
		params.Sections = secs
	}
	return params, nil
}

// ListShares returns all shares attached to an accessible website, link, pixel, or board.
func (s *Service) ListShares(ctx context.Context, p domain.Principal, entityType domain.ShareEntityType, entityID uuid.UUID) ([]domain.Share, error) {
	if err := s.requireLPBSStore(); err != nil {
		return nil, err
	}
	if !entityType.IsValid() || entityID == uuid.Nil {
		return nil, fmt.Errorf("%w: valid entityType and entityId are required", domain.ErrValidation)
	}
	if _, _, err := s.resolveShareEntityAccess(ctx, p, entityType, entityID); err != nil {
		return nil, err
	}
	return s.lpbs.ListSharesByEntity(ctx, entityType, entityID)
}

// GetShare returns a single share if the caller can access its target entity.
func (s *Service) GetShare(ctx context.Context, p domain.Principal, shareID uuid.UUID) (domain.Share, error) {
	if err := s.requireLPBSStore(); err != nil {
		return domain.Share{}, err
	}
	sh, err := s.lpbs.GetShareByID(ctx, shareID)
	if err != nil {
		return domain.Share{}, err
	}
	if _, _, err := s.resolveShareEntityAccess(ctx, p, sh.EntityType, sh.EntityID); err != nil {
		return domain.Share{}, err
	}
	return sh, nil
}

// CreateShare creates a typed-FK public share when the caller has manage permission on the target entity.
func (s *Service) CreateShare(
	ctx context.Context,
	p domain.Principal,
	entityType domain.ShareEntityType,
	entityID uuid.UUID,
	name, slug string,
	params domain.ShareParameters,
) (domain.Share, error) {
	if err := s.requireLPBSStore(); err != nil {
		return domain.Share{}, err
	}
	if !entityType.IsValid() || entityID == uuid.Nil {
		return domain.Share{}, fmt.Errorf("%w: valid entityType and entityId are required", domain.ErrValidation)
	}
	_, canManage, err := s.resolveShareEntityAccess(ctx, p, entityType, entityID)
	if err != nil {
		return domain.Share{}, err
	}
	if !canManage {
		return domain.Share{}, domain.ErrForbidden
	}
	if entityType == domain.ShareEntityBoard {
		b, err := s.lpbs.GetBoardByID(ctx, entityID)
		if err != nil {
			return domain.Share{}, err
		}
		if b.Type == domain.BoardTypeDashboard {
			return domain.Share{}, fmt.Errorf("%w: dashboard boards cannot be shared", domain.ErrValidation)
		}
		if err := s.validateBoardEntitiesManageable(ctx, p, b); err != nil {
			return domain.Share{}, err
		}
	}

	cleanName, err := validateEntityName("share", name)
	if err != nil {
		return domain.Share{}, err
	}
	cleanSlug, err := validateOrGenerateSlug(slug)
	if err != nil {
		return domain.Share{}, err
	}
	cleanParams, err := validateServiceShareParameters(params)
	if err != nil {
		return domain.Share{}, err
	}

	now := s.now()
	idCopy := entityID
	createdBy := p.User.ID
	sh := domain.Share{
		ID:         uuid.New(),
		Slug:       cleanSlug,
		Name:       cleanName,
		EntityType: entityType,
		EntityID:   entityID,
		CreatedBy:  &createdBy,
		Parameters: cleanParams,
		CreatedAt:  now,
		UpdatedAt:  now,
	}
	switch entityType {
	case domain.ShareEntityWebsite:
		sh.WebsiteID = &idCopy
	case domain.ShareEntityLink:
		sh.LinkID = &idCopy
	case domain.ShareEntityPixel:
		sh.PixelID = &idCopy
	case domain.ShareEntityBoard:
		sh.BoardID = &idCopy
	}
	return s.lpbs.CreateShare(ctx, sh)
}

// UpdateShare updates a share's name, slug, and parameters when the caller has manage permission on the target entity.
func (s *Service) UpdateShare(ctx context.Context, p domain.Principal, shareID uuid.UUID, name, slug string, params domain.ShareParameters) (domain.Share, error) {
	if err := s.requireLPBSStore(); err != nil {
		return domain.Share{}, err
	}
	sh, err := s.lpbs.GetShareByID(ctx, shareID)
	if err != nil {
		return domain.Share{}, err
	}
	_, canManage, err := s.resolveShareEntityAccess(ctx, p, sh.EntityType, sh.EntityID)
	if err != nil {
		return domain.Share{}, err
	}
	if !canManage {
		return domain.Share{}, domain.ErrForbidden
	}
	if sh.EntityType == domain.ShareEntityBoard {
		b, err := s.lpbs.GetBoardByID(ctx, sh.EntityID)
		if err != nil {
			return domain.Share{}, err
		}
		if err := s.validateBoardEntitiesManageable(ctx, p, b); err != nil {
			return domain.Share{}, err
		}
	}

	cleanName, err := validateEntityName("share", name)
	if err != nil {
		return domain.Share{}, err
	}
	cleanSlug, err := validateSlug(slug)
	if err != nil {
		return domain.Share{}, err
	}
	cleanParams, err := validateServiceShareParameters(params)
	if err != nil {
		return domain.Share{}, err
	}

	sh.Name = cleanName
	sh.Slug = cleanSlug
	sh.Parameters = cleanParams
	sh.UpdatedAt = s.now()
	updated, err := s.lpbs.UpdateShare(ctx, sh)
	if err != nil {
		return domain.Share{}, err
	}
	s.InvalidateShareScopeCache(shareID)
	return updated, nil
}

// DeleteShare deletes a share when the caller has manage permission on the target entity.
func (s *Service) DeleteShare(ctx context.Context, p domain.Principal, shareID uuid.UUID) error {
	if err := s.requireLPBSStore(); err != nil {
		return err
	}
	sh, err := s.lpbs.GetShareByID(ctx, shareID)
	if err != nil {
		return err
	}
	_, canManage, err := s.resolveShareEntityAccess(ctx, p, sh.EntityType, sh.EntityID)
	if err != nil {
		return err
	}
	if !canManage {
		return domain.ErrForbidden
	}
	if err := s.lpbs.DeleteShare(ctx, shareID); err != nil {
		return err
	}
	s.InvalidateShareScopeCache(shareID)
	return nil
}

func (s *Service) collectScopedBoardEntities(ctx context.Context, board domain.Board) (websiteIDs, linkIDs, pixelIDs []uuid.UUID, err error) {
	type candidateSet struct {
		websites []uuid.UUID
		links    []uuid.UUID
		pixels   []uuid.UUID
		unknown  []uuid.UUID
	}
	var cands candidateSet
	seenW := make(map[uuid.UUID]bool)
	seenL := make(map[uuid.UUID]bool)
	seenP := make(map[uuid.UUID]bool)
	seenU := make(map[uuid.UUID]bool)

	addW := func(id uuid.UUID) {
		if id != uuid.Nil && !seenW[id] {
			seenW[id] = true
			cands.websites = append(cands.websites, id)
		}
	}
	addL := func(id uuid.UUID) {
		if id != uuid.Nil && !seenL[id] {
			seenL[id] = true
			cands.links = append(cands.links, id)
		}
	}
	addP := func(id uuid.UUID) {
		if id != uuid.Nil && !seenP[id] {
			seenP[id] = true
			cands.pixels = append(cands.pixels, id)
		}
	}
	addU := func(id uuid.UUID) {
		if id != uuid.Nil && !seenU[id] {
			seenU[id] = true
			cands.unknown = append(cands.unknown, id)
		}
	}

	if board.Parameters.WebsiteID != nil {
		addW(*board.Parameters.WebsiteID)
	}
	if board.Parameters.LinkID != nil {
		addL(*board.Parameters.LinkID)
	}
	if board.Parameters.PixelID != nil {
		addP(*board.Parameters.PixelID)
	}
	for _, row := range board.Parameters.Rows {
		for _, col := range row.Columns {
			if col.Component == nil {
				continue
			}
			if col.Component.WebsiteID != nil {
				addW(*col.Component.WebsiteID)
			}
			if col.Component.EntityID == nil {
				continue
			}
			eid := *col.Component.EntityID
			switch col.Component.EntityType {
			case "website":
				addW(eid)
			case "link":
				addL(eid)
			case "pixel":
				addP(eid)
			case "":
				switch board.Type {
				case domain.BoardTypeWebsite:
					addW(eid)
				case domain.BoardTypeLink:
					addL(eid)
				case domain.BoardTypePixel:
					addP(eid)
				default:
					if col.Component.WebsiteID != nil {
						addW(eid)
					} else {
						addU(eid)
					}
				}
			}
		}
	}

	var ownerPrincipal *domain.Principal
	if board.TeamID != nil {
		if _, err := s.store.GetTeamByID(ctx, *board.TeamID); err != nil {
			if errors.Is(err, domain.ErrNotFound) {
				return nil, nil, nil, nil
			}
			return nil, nil, nil, err
		}
	} else if board.UserID != nil {
		owner, err := s.store.GetUserByID(ctx, *board.UserID)
		if err != nil {
			if errors.Is(err, domain.ErrNotFound) {
				return nil, nil, nil, nil
			}
			return nil, nil, nil, err
		}
		if !owner.IsActive {
			return nil, nil, nil, nil
		}
		p := domain.Principal{User: owner}
		ownerPrincipal = &p
	}

	allowWebsite := func(id uuid.UUID) (bool, error) {
		if board.TeamID != nil {
			w, err := s.store.GetWebsiteByID(ctx, id)
			if errors.Is(err, domain.ErrNotFound) {
				return false, nil
			}
			if err != nil {
				return false, err
			}
			return w.TeamID != nil && *w.TeamID == *board.TeamID, nil
		}
		if ownerPrincipal == nil {
			return false, nil
		}
		wa, err := s.resolveWebsiteAccess(ctx, *ownerPrincipal, id)
		if errors.Is(err, domain.ErrNotFound) {
			return false, nil
		}
		if err != nil {
			return false, err
		}
		return wa.canManage, nil
	}

	allowLink := func(id uuid.UUID) (bool, error) {
		if board.TeamID != nil {
			l, err := s.lpbs.GetLinkByID(ctx, id)
			if errors.Is(err, domain.ErrNotFound) {
				return false, nil
			}
			if err != nil {
				return false, err
			}
			return l.TeamID != nil && *l.TeamID == *board.TeamID, nil
		}
		if ownerPrincipal == nil {
			return false, nil
		}
		la, err := s.resolveLinkAccess(ctx, *ownerPrincipal, id)
		if errors.Is(err, domain.ErrNotFound) {
			return false, nil
		}
		if err != nil {
			return false, err
		}
		return la.canManage, nil
	}

	allowPixel := func(id uuid.UUID) (bool, error) {
		if board.TeamID != nil {
			px, err := s.lpbs.GetPixelByID(ctx, id)
			if errors.Is(err, domain.ErrNotFound) {
				return false, nil
			}
			if err != nil {
				return false, err
			}
			return px.TeamID != nil && *px.TeamID == *board.TeamID, nil
		}
		if ownerPrincipal == nil {
			return false, nil
		}
		pa, err := s.resolvePixelAccess(ctx, *ownerPrincipal, id)
		if errors.Is(err, domain.ErrNotFound) {
			return false, nil
		}
		if err != nil {
			return false, err
		}
		return pa.canManage, nil
	}

	outWSet := make(map[uuid.UUID]bool)
	outLSet := make(map[uuid.UUID]bool)
	outPSet := make(map[uuid.UUID]bool)

	for _, id := range cands.websites {
		ok, err := allowWebsite(id)
		if err != nil {
			return nil, nil, nil, err
		}
		if ok && !outWSet[id] {
			outWSet[id] = true
			websiteIDs = append(websiteIDs, id)
		}
	}
	for _, id := range cands.links {
		ok, err := allowLink(id)
		if err != nil {
			return nil, nil, nil, err
		}
		if ok && !outLSet[id] {
			outLSet[id] = true
			linkIDs = append(linkIDs, id)
		}
	}
	for _, id := range cands.pixels {
		ok, err := allowPixel(id)
		if err != nil {
			return nil, nil, nil, err
		}
		if ok && !outPSet[id] {
			outPSet[id] = true
			pixelIDs = append(pixelIDs, id)
		}
	}
	for _, id := range cands.unknown {
		if ok, err := allowWebsite(id); err != nil {
			return nil, nil, nil, err
		} else if ok {
			if !outWSet[id] {
				outWSet[id] = true
				websiteIDs = append(websiteIDs, id)
			}
			continue
		}
		if ok, err := allowLink(id); err != nil {
			return nil, nil, nil, err
		} else if ok {
			if !outLSet[id] {
				outLSet[id] = true
				linkIDs = append(linkIDs, id)
			}
			continue
		}
		if ok, err := allowPixel(id); err != nil {
			return nil, nil, nil, err
		} else if ok {
			if !outPSet[id] {
				outPSet[id] = true
				pixelIDs = append(pixelIDs, id)
			}
		}
	}

	return websiteIDs, linkIDs, pixelIDs, nil
}

func (s *Service) buildShareTokenPayload(ctx context.Context, sh domain.Share) (domain.ShareTokenPayload, error) {
	params := sh.Parameters
	if params.Sections != nil {
		secs := make(map[string]bool, len(params.Sections))
		for k, v := range params.Sections {
			secs[k] = v
		}
		if sh.EntityType == domain.ShareEntityBoard {
			secs["sessions"] = false
		}
		params.Sections = secs
	}

	payload := domain.ShareTokenPayload{
		ShareID:    sh.ID,
		Slug:       sh.Slug,
		EntityType: sh.EntityType,
		EntityID:   sh.EntityID,
		Parameters: params,
	}

	switch sh.EntityType {
	case domain.ShareEntityWebsite:
		w, err := s.store.GetWebsiteByID(ctx, sh.EntityID)
		if err != nil {
			return domain.ShareTokenPayload{}, err
		}
		if err := s.ensureOwnerActive(ctx, w.UserID, w.TeamID); err != nil {
			return domain.ShareTokenPayload{}, err
		}
		payload.WebsiteIDs = []uuid.UUID{sh.EntityID}
	case domain.ShareEntityLink:
		l, err := s.lpbs.GetLinkByID(ctx, sh.EntityID)
		if err != nil {
			return domain.ShareTokenPayload{}, err
		}
		if err := s.ensureOwnerActive(ctx, l.UserID, l.TeamID); err != nil {
			return domain.ShareTokenPayload{}, err
		}
		payload.LinkIDs = []uuid.UUID{sh.EntityID}
	case domain.ShareEntityPixel:
		px, err := s.lpbs.GetPixelByID(ctx, sh.EntityID)
		if err != nil {
			return domain.ShareTokenPayload{}, err
		}
		if err := s.ensureOwnerActive(ctx, px.UserID, px.TeamID); err != nil {
			return domain.ShareTokenPayload{}, err
		}
		payload.PixelIDs = []uuid.UUID{sh.EntityID}
	case domain.ShareEntityBoard:
		bid := sh.EntityID
		payload.BoardID = &bid
		board, err := s.lpbs.GetBoardByID(ctx, sh.EntityID)
		if err != nil {
			return domain.ShareTokenPayload{}, err
		}
		if err := s.ensureOwnerActive(ctx, board.UserID, board.TeamID); err != nil {
			return domain.ShareTokenPayload{}, err
		}
		wIDs, lIDs, pIDs, err := s.collectScopedBoardEntities(ctx, board)
		if err != nil {
			return domain.ShareTokenPayload{}, err
		}
		payload.WebsiteIDs = wIDs
		payload.LinkIDs = lIDs
		payload.PixelIDs = pIDs
	default:
		return domain.ShareTokenPayload{}, fmt.Errorf("%w: invalid share entityType %q", domain.ErrValidation, sh.EntityType)
	}

	return payload, nil
}

// ResolvePublicShare resolves a public share by slug, builds its live scoped payload, and mints an HMAC-SHA256 token.
func (s *Service) ResolvePublicShare(ctx context.Context, slug string) (domain.Share, domain.ShareTokenPayload, string, error) {
	if err := s.requireLPBSStore(); err != nil {
		return domain.Share{}, domain.ShareTokenPayload{}, "", err
	}
	trimmed := strings.TrimSpace(slug)
	if trimmed == "" {
		return domain.Share{}, domain.ShareTokenPayload{}, "", domain.ErrNotFound
	}
	sh, err := s.lpbs.GetShareBySlug(ctx, trimmed)
	if err != nil {
		return domain.Share{}, domain.ShareTokenPayload{}, "", err
	}
	payload, err := s.buildShareTokenPayload(ctx, sh)
	if err != nil {
		return domain.Share{}, domain.ShareTokenPayload{}, "", err
	}
	tok, err := signShareToken(s.shareSigningKey(), payload)
	if err != nil {
		return domain.Share{}, domain.ShareTokenPayload{}, "", err
	}
	return sh, payload, tok, nil
}

// VerifyPublicShareToken verifies the HMAC token signature, matches slug, re-fetches the live share row,
// and recomputes live entity scoping.
func (s *Service) VerifyPublicShareToken(ctx context.Context, slug, tokenStr string) (domain.Share, domain.ShareTokenPayload, error) {
	if err := s.requireLPBSStore(); err != nil {
		return domain.Share{}, domain.ShareTokenPayload{}, err
	}
	trimmedSlug := strings.TrimSpace(slug)
	if trimmedSlug == "" {
		return domain.Share{}, domain.ShareTokenPayload{}, fmt.Errorf("%w: share slug is required", domain.ErrUnauthorized)
	}
	parsed, err := verifyShareTokenSignature(s.shareSigningKey(), tokenStr)
	if err != nil {
		return domain.Share{}, domain.ShareTokenPayload{}, err
	}
	if parsed.Slug != trimmedSlug {
		return domain.Share{}, domain.ShareTokenPayload{}, fmt.Errorf("%w: share token slug mismatch", domain.ErrUnauthorized)
	}

	now := s.now()
	if cachedShare, cachedPayload, ok := s.shareScopeCache.get(parsed.ShareID, now); ok {
		if cachedShare.Slug != trimmedSlug || cachedShare.ID != parsed.ShareID || cachedShare.EntityType != parsed.EntityType || cachedShare.EntityID != parsed.EntityID {
			return domain.Share{}, domain.ShareTokenPayload{}, fmt.Errorf("%w: share token identity mismatch", domain.ErrUnauthorized)
		}
		return cachedShare, cachedPayload, nil
	}

	liveShare, err := s.lpbs.GetShareBySlug(ctx, trimmedSlug)
	if err != nil {
		return domain.Share{}, domain.ShareTokenPayload{}, err
	}
	if liveShare.ID != parsed.ShareID || liveShare.EntityType != parsed.EntityType || liveShare.EntityID != parsed.EntityID {
		return domain.Share{}, domain.ShareTokenPayload{}, fmt.Errorf("%w: share token identity mismatch", domain.ErrUnauthorized)
	}

	livePayload, err := s.buildShareTokenPayload(ctx, liveShare)
	if err != nil {
		return domain.Share{}, domain.ShareTokenPayload{}, err
	}
	s.shareScopeCache.set(parsed.ShareID, liveShare, livePayload, now)
	return liveShare, livePayload, nil
}

// IsSharedSectionAllowed checks section visibility while enforcing that row-level sessions are never exposed on board shares.
func IsSharedSectionAllowed(tok domain.ShareTokenPayload, section string) bool {
	if tok.EntityType == domain.ShareEntityBoard && section == "sessions" {
		return false
	}
	return tok.Parameters.IsSectionAllowed(section)
}

func hasInteractiveShareFilters(f store.AnalyticsFilter) bool {
	return len(f.Predicates) > 0 ||
		len(f.PropertyFilters) > 0 ||
		f.SegmentID != nil ||
		f.CohortID != nil ||
		f.ExcludeBounce ||
		strings.TrimSpace(f.Match) != "" ||
		strings.TrimSpace(f.Search) != ""
}

func validateSharedFilter(tok domain.ShareTokenPayload, f store.AnalyticsFilter) error {
	for _, pred := range f.Predicates {
		switch pred.Field {
		case "distinctId":
			if tok.EntityType == domain.ShareEntityBoard || !IsSharedSectionAllowed(tok, "sessions") {
				return domain.ErrForbidden
			}
		case "utmSource", "utmMedium", "utmCampaign", "utmContent", "utmTerm":
			if !IsSharedSectionAllowed(tok, "utm") {
				return domain.ErrForbidden
			}
		case "event", "eventName":
			if !IsSharedSectionAllowed(tok, "events") {
				return domain.ErrForbidden
			}
		}
	}
	if f.Compare != "" && !IsSharedSectionAllowed(tok, "compare") {
		return domain.ErrForbidden
	}
	if f.SegmentID != nil || f.CohortID != nil {
		return domain.ErrForbidden
	}
	if !tok.Parameters.IsFilterAllowed() && hasInteractiveShareFilters(f) {
		return fmt.Errorf("%w: filtering is disabled on this share", domain.ErrForbidden)
	}
	return nil
}

func resolveShareTarget(tok domain.ShareTokenPayload, targetID uuid.UUID) (domain.ShareEntityType, uuid.UUID, error) {
	if targetID == uuid.Nil {
		switch tok.EntityType {
		case domain.ShareEntityWebsite, domain.ShareEntityLink, domain.ShareEntityPixel:
			targetID = tok.EntityID
		default:
			return "", uuid.Nil, domain.ErrNotFound
		}
	}
	for _, id := range tok.WebsiteIDs {
		if id == targetID {
			return domain.ShareEntityWebsite, targetID, nil
		}
	}
	for _, id := range tok.LinkIDs {
		if id == targetID {
			return domain.ShareEntityLink, targetID, nil
		}
	}
	for _, id := range tok.PixelIDs {
		if id == targetID {
			return domain.ShareEntityPixel, targetID, nil
		}
	}
	return "", uuid.Nil, domain.ErrNotFound
}

func (s *Service) validateSharedQueryBase(tok domain.ShareTokenPayload, targetID uuid.UUID, f store.AnalyticsFilter, section string) (domain.ShareEntityType, uuid.UUID, error) {
	if err := s.requireLPBSStore(); err != nil {
		return "", uuid.Nil, err
	}
	kind, resolvedID, err := resolveShareTarget(tok, targetID)
	if err != nil {
		return "", uuid.Nil, err
	}
	if !IsSharedSectionAllowed(tok, section) {
		return "", uuid.Nil, domain.ErrForbidden
	}
	if err := validateSharedFilter(tok, f); err != nil {
		return "", uuid.Nil, err
	}
	return kind, resolvedID, nil
}

func (s *Service) clampSharedWindow(
	ctx context.Context,
	startAt, endAt time.Time,
	resetAt *time.Time,
	fetchDateRange func(context.Context) (domain.DateRange, error),
) (time.Time, time.Time, error) {
	if startAt.Before(sharedMinDateBound) {
		dr, err := fetchDateRange(ctx)
		if err != nil {
			return time.Time{}, time.Time{}, err
		}
		if dr.StartDate != nil {
			startAt = *dr.StartDate
		} else {
			startAt = sharedMinDateBound
		}
	}
	if resetAt != nil && startAt.Before(*resetAt) {
		startAt = *resetAt
	}
	if endAt.Sub(startAt) > maxSharedWindowSpan {
		startAt = endAt.Add(-maxSharedWindowSpan)
	}
	return startAt, endAt, nil
}

func (s *Service) prepareSharedEntityWindow(
	ctx context.Context,
	kind store.EntityEventKind,
	entityID uuid.UUID,
	startAt, endAt time.Time,
	defaultSpan time.Duration,
) (time.Time, time.Time, error) {
	startAt, endAt, err := s.normalizeWindow(startAt, endAt, defaultSpan)
	if err != nil {
		return time.Time{}, time.Time{}, err
	}
	return s.clampSharedWindow(ctx, startAt, endAt, nil, func(ctx context.Context) (domain.DateRange, error) {
		return s.lpbs.GetEntityDateRange(ctx, kind, entityID)
	})
}

func (s *Service) prepareSharedWebsiteFilter(ctx context.Context, websiteID uuid.UUID, f store.AnalyticsFilter) (store.AnalyticsFilter, domain.Website, error) {
	if err := s.requireAnalyticsStore(); err != nil {
		return store.AnalyticsFilter{}, domain.Website{}, err
	}
	w, err := s.store.GetWebsiteByID(ctx, websiteID)
	if err != nil {
		return store.AnalyticsFilter{}, domain.Website{}, err
	}
	f.WebsiteID = websiteID
	startAt, endAt, err := s.normalizeWindow(f.StartAt, f.EndAt, 24*time.Hour)
	if err != nil {
		return store.AnalyticsFilter{}, domain.Website{}, err
	}
	startAt, endAt, err = s.clampSharedWindow(ctx, startAt, endAt, w.ResetAt, func(ctx context.Context) (domain.DateRange, error) {
		return s.analytics.GetDateRange(ctx, websiteID)
	})
	if err != nil {
		return store.AnalyticsFilter{}, domain.Website{}, err
	}
	f.StartAt = startAt
	f.EndAt = endAt
	tz, _, err := validateServiceTimezone(f.Timezone)
	if err != nil {
		return store.AnalyticsFilter{}, domain.Website{}, err
	}
	f.Timezone = tz
	if f.Unit != "" && !isValidServiceUnit(f.Unit) {
		return store.AnalyticsFilter{}, domain.Website{}, fmt.Errorf("%w: unsupported time unit %q", domain.ErrValidation, f.Unit)
	}
	f.Unit = store.ResolveUnit(f.StartAt, f.EndAt, f.Unit)
	return f, w, nil
}

// GetSharedRealtime returns the 30-minute active visitor count for a shared website when the realtime section is enabled.
func (s *Service) GetSharedRealtime(ctx context.Context, tok domain.ShareTokenPayload, targetID uuid.UUID) (int64, error) {
	kind, resolvedID, err := s.validateSharedQueryBase(tok, targetID, store.AnalyticsFilter{}, "realtime")
	if err != nil {
		return 0, err
	}
	if kind != domain.ShareEntityWebsite {
		return 0, domain.ErrNotFound
	}
	now := s.now()
	prep, _, err := s.prepareSharedWebsiteFilter(ctx, resolvedID, store.AnalyticsFilter{
		StartAt:  now.Add(-30 * time.Minute),
		EndAt:    now,
		Timezone: "UTC",
		Unit:     store.UnitMinute,
	})
	if err != nil {
		return 0, err
	}
	if prep.EndAt.Before(prep.StartAt) {
		return 0, nil
	}
	stats, err := s.analytics.GetWebsiteStats(ctx, prep)
	if err != nil {
		return 0, err
	}
	return stats.Visitors, nil
}

// GetSharedStats returns summary stats for an entity authorized by tok.
func (s *Service) GetSharedStats(ctx context.Context, tok domain.ShareTokenPayload, targetID uuid.UUID, f store.AnalyticsFilter) (domain.StatsWithComparison, error) {
	kind, resolvedID, err := s.validateSharedQueryBase(tok, targetID, f, "overview")
	if err != nil {
		return domain.StatsWithComparison{}, err
	}

	switch kind {
	case domain.ShareEntityWebsite:
		prep, w, err := s.prepareSharedWebsiteFilter(ctx, resolvedID, f)
		if err != nil {
			return domain.StatsWithComparison{}, err
		}
		compare := prep.Compare
		if compare == "" {
			compare = "prev"
		}
		if compare != "prev" && compare != "yoy" {
			return domain.StatsWithComparison{}, fmt.Errorf("%w: unsupported compare mode %q", domain.ErrValidation, compare)
		}
		prep.Compare = ""
		if prep.EndAt.Before(prep.StartAt) {
			return domain.StatsWithComparison{}, nil
		}
		current, err := s.analytics.GetWebsiteStats(ctx, prep)
		if err != nil {
			return domain.StatsWithComparison{}, err
		}
		now := s.now()
		cmpStart, cmpEnd, ok := store.ComputeCompareRange(compare, prep.StartAt, prep.EndAt, &now)
		if !ok {
			return domain.StatsWithComparison{}, fmt.Errorf("%w: unsupported compare mode %q", domain.ErrValidation, compare)
		}
		var comparison domain.StatsSummary
		if !cmpEnd.Before(cmpStart) {
			if w.ResetAt != nil {
				if cmpEnd.Before(*w.ResetAt) {
					return domain.StatsWithComparison{StatsSummary: current}, nil
				}
				if cmpStart.Before(*w.ResetAt) {
					cmpStart = *w.ResetAt
				}
			}
			cmpFilter := prep
			cmpFilter.StartAt = cmpStart
			cmpFilter.EndAt = cmpEnd
			comparison, err = s.analytics.GetWebsiteStats(ctx, cmpFilter)
			if err != nil {
				return domain.StatsWithComparison{}, err
			}
		}
		return domain.StatsWithComparison{StatsSummary: current, Comparison: comparison}, nil
	case domain.ShareEntityLink:
		if _, err := s.lpbs.GetLinkByID(ctx, resolvedID); err != nil {
			return domain.StatsWithComparison{}, err
		}
		startAt, endAt, err := s.prepareSharedEntityWindow(ctx, store.EntityEventLink, resolvedID, f.StartAt, f.EndAt, 24*time.Hour)
		if err != nil {
			return domain.StatsWithComparison{}, err
		}
		if endAt.Before(startAt) {
			return domain.StatsWithComparison{}, nil
		}
		return s.getEntityStatsWithCompare(ctx, store.EntityEventLink, resolvedID, startAt, endAt, f.Compare)
	case domain.ShareEntityPixel:
		if _, err := s.lpbs.GetPixelByID(ctx, resolvedID); err != nil {
			return domain.StatsWithComparison{}, err
		}
		startAt, endAt, err := s.prepareSharedEntityWindow(ctx, store.EntityEventPixel, resolvedID, f.StartAt, f.EndAt, 24*time.Hour)
		if err != nil {
			return domain.StatsWithComparison{}, err
		}
		if endAt.Before(startAt) {
			return domain.StatsWithComparison{}, nil
		}
		return s.getEntityStatsWithCompare(ctx, store.EntityEventPixel, resolvedID, startAt, endAt, f.Compare)
	default:
		return domain.StatsWithComparison{}, domain.ErrNotFound
	}
}

// GetSharedPageviews returns time-bucketed hit/visitor series for an entity authorized by tok.
func (s *Service) GetSharedPageviews(ctx context.Context, tok domain.ShareTokenPayload, targetID uuid.UUID, f store.AnalyticsFilter) (domain.PageviewsSeries, error) {
	kind, resolvedID, err := s.validateSharedQueryBase(tok, targetID, f, "overview")
	if err != nil {
		return domain.PageviewsSeries{}, err
	}

	switch kind {
	case domain.ShareEntityWebsite:
		prep, w, err := s.prepareSharedWebsiteFilter(ctx, resolvedID, f)
		if err != nil {
			return domain.PageviewsSeries{}, err
		}
		if prep.Compare != "" && prep.Compare != "prev" && prep.Compare != "yoy" {
			return domain.PageviewsSeries{}, fmt.Errorf("%w: unsupported compare mode %q", domain.ErrValidation, prep.Compare)
		}
		if prep.EndAt.Before(prep.StartAt) {
			return domain.PageviewsSeries{
				Pageviews: []domain.SeriesPoint{},
				Sessions:  []domain.SeriesPoint{},
				StartDate: prep.StartAt,
				EndDate:   prep.EndAt,
			}, nil
		}
		compare := prep.Compare
		prep.Compare = ""
		series, err := s.analytics.GetPageviewsSeries(ctx, prep)
		if err != nil {
			return domain.PageviewsSeries{}, err
		}
		if compare == "prev" || compare == "yoy" {
			now := s.now()
			cmpStart, cmpEnd, ok := store.ComputeCompareRange(compare, prep.StartAt, prep.EndAt, &now)
			if !ok {
				return domain.PageviewsSeries{}, fmt.Errorf("%w: unsupported compare mode %q", domain.ErrValidation, compare)
			}
			if cmpEnd.Before(cmpStart) || (w.ResetAt != nil && cmpEnd.Before(*w.ResetAt)) {
				series.Compare = &domain.PageviewsSeries{
					Pageviews: []domain.SeriesPoint{},
					Sessions:  []domain.SeriesPoint{},
					StartDate: cmpStart,
					EndDate:   cmpEnd,
				}
				return series, nil
			}
			cmpFilter := prep
			cmpFilter.StartAt = cmpStart
			cmpFilter.EndAt = cmpEnd
			if w.ResetAt != nil && cmpFilter.StartAt.Before(*w.ResetAt) {
				cmpFilter.StartAt = *w.ResetAt
			}
			cmpSeries, err := s.analytics.GetPageviewsSeries(ctx, cmpFilter)
			if err != nil {
				return domain.PageviewsSeries{}, err
			}
			if w.ResetAt != nil && cmpFilter.StartAt.After(cmpStart) {
				cmpSeries.Pageviews = store.ZeroFillSeries(cmpStart, cmpEnd, prep.Unit, prep.Timezone, cmpSeries.Pageviews)
				cmpSeries.Sessions = store.ZeroFillSeries(cmpStart, cmpEnd, prep.Unit, prep.Timezone, cmpSeries.Sessions)
			}
			cmpSeries.StartDate = cmpStart
			cmpSeries.EndDate = cmpEnd
			series.Compare = &cmpSeries
		}
		return series, nil
	case domain.ShareEntityLink:
		if _, err := s.lpbs.GetLinkByID(ctx, resolvedID); err != nil {
			return domain.PageviewsSeries{}, err
		}
		startAt, endAt, err := s.prepareSharedEntityWindow(ctx, store.EntityEventLink, resolvedID, f.StartAt, f.EndAt, 24*time.Hour)
		if err != nil {
			return domain.PageviewsSeries{}, err
		}
		if endAt.Before(startAt) {
			return domain.PageviewsSeries{
				Pageviews: []domain.SeriesPoint{},
				Sessions:  []domain.SeriesPoint{},
				StartDate: startAt,
				EndDate:   endAt,
			}, nil
		}
		return s.getEntityPageviewsWithCompare(ctx, store.EntityEventLink, resolvedID, startAt, endAt, f.Timezone, f.Unit, f.Compare)
	case domain.ShareEntityPixel:
		if _, err := s.lpbs.GetPixelByID(ctx, resolvedID); err != nil {
			return domain.PageviewsSeries{}, err
		}
		startAt, endAt, err := s.prepareSharedEntityWindow(ctx, store.EntityEventPixel, resolvedID, f.StartAt, f.EndAt, 24*time.Hour)
		if err != nil {
			return domain.PageviewsSeries{}, err
		}
		if endAt.Before(startAt) {
			return domain.PageviewsSeries{
				Pageviews: []domain.SeriesPoint{},
				Sessions:  []domain.SeriesPoint{},
				StartDate: startAt,
				EndDate:   endAt,
			}, nil
		}
		return s.getEntityPageviewsWithCompare(ctx, store.EntityEventPixel, resolvedID, startAt, endAt, f.Timezone, f.Unit, f.Compare)
	default:
		return domain.PageviewsSeries{}, domain.ErrNotFound
	}
}

// GetSharedMetrics returns breakdown metrics for an entity authorized by tok.
func (s *Service) GetSharedMetrics(ctx context.Context, tok domain.ShareTokenPayload, targetID uuid.UUID, metricType string, f store.AnalyticsFilter) ([]domain.MetricRow, error) {
	if tok.EntityType == domain.ShareEntityBoard && (metricType == "sessions" || metricType == "distinctId") {
		return nil, fmt.Errorf("%w: %s metric is not allowed on board shares", domain.ErrForbidden, metricType)
	}

	if err := s.requireLPBSStore(); err != nil {
		return nil, err
	}
	kind, resolvedID, err := resolveShareTarget(tok, targetID)
	if err != nil {
		return nil, err
	}
	if err := validateSharedFilter(tok, f); err != nil {
		return nil, err
	}

	switch metricType {
	case "sessions", "distinctId":
		if !IsSharedSectionAllowed(tok, "sessions") {
			return nil, domain.ErrForbidden
		}
	case "event":
		if !IsSharedSectionAllowed(tok, "events") {
			return nil, domain.ErrForbidden
		}
	case "utmSource", "utmMedium", "utmCampaign", "utmContent", "utmTerm":
		if !IsSharedSectionAllowed(tok, "utm") {
			return nil, domain.ErrForbidden
		}
	case "path", "fullPath", "entry", "exit", "referrer", "domain", "title", "query", "tag", "hostname",
		"channel", "browser", "os", "device", "screen", "language", "country", "city", "region":
		if !IsSharedSectionAllowed(tok, "overview") && !IsSharedSectionAllowed(tok, "breakdown") {
			return nil, domain.ErrForbidden
		}
	default:
		return nil, fmt.Errorf("%w: unsupported metric type %q", domain.ErrValidation, metricType)
	}

	switch kind {
	case domain.ShareEntityWebsite:
		queryMetric := metricType
		if metricType == "sessions" && tok.EntityType == domain.ShareEntityWebsite {
			queryMetric = "distinctId"
		}
		if !store.IsValidMetricType(queryMetric) {
			return nil, fmt.Errorf("%w: unsupported metric type %q", domain.ErrValidation, metricType)
		}
		prep, _, err := s.prepareSharedWebsiteFilter(ctx, resolvedID, f)
		if err != nil {
			return nil, err
		}
		if prep.EndAt.Before(prep.StartAt) {
			return []domain.MetricRow{}, nil
		}
		return s.analytics.GetMetrics(ctx, queryMetric, prep)
	case domain.ShareEntityLink:
		if _, err := s.lpbs.GetLinkByID(ctx, resolvedID); err != nil {
			return nil, err
		}
		startAt, endAt, err := s.prepareSharedEntityWindow(ctx, store.EntityEventLink, resolvedID, f.StartAt, f.EndAt, 24*time.Hour)
		if err != nil {
			return nil, err
		}
		if endAt.Before(startAt) {
			return []domain.MetricRow{}, nil
		}
		return s.getEntityMetrics(ctx, store.EntityEventLink, resolvedID, metricType, startAt, endAt, f.Limit, f.Offset)
	case domain.ShareEntityPixel:
		if _, err := s.lpbs.GetPixelByID(ctx, resolvedID); err != nil {
			return nil, err
		}
		startAt, endAt, err := s.prepareSharedEntityWindow(ctx, store.EntityEventPixel, resolvedID, f.StartAt, f.EndAt, 24*time.Hour)
		if err != nil {
			return nil, err
		}
		if endAt.Before(startAt) {
			return []domain.MetricRow{}, nil
		}
		return s.getEntityMetrics(ctx, store.EntityEventPixel, resolvedID, metricType, startAt, endAt, f.Limit, f.Offset)
	default:
		return nil, domain.ErrNotFound
	}
}

// GetSharedDateRange returns the earliest and latest event timestamps for an entity authorized by tok.
func (s *Service) GetSharedDateRange(ctx context.Context, tok domain.ShareTokenPayload, targetID uuid.UUID) (domain.DateRange, error) {
	kind, resolvedID, err := s.validateSharedQueryBase(tok, targetID, store.AnalyticsFilter{}, "overview")
	if err != nil {
		return domain.DateRange{}, err
	}

	switch kind {
	case domain.ShareEntityWebsite:
		if err := s.requireAnalyticsStore(); err != nil {
			return domain.DateRange{}, err
		}
		w, err := s.store.GetWebsiteByID(ctx, resolvedID)
		if err != nil {
			return domain.DateRange{}, err
		}
		dr, err := s.analytics.GetDateRange(ctx, resolvedID)
		if err != nil {
			return domain.DateRange{}, err
		}
		if w.ResetAt != nil {
			if dr.EndDate != nil && dr.EndDate.Before(*w.ResetAt) {
				return domain.DateRange{}, nil
			}
			if dr.StartDate != nil && dr.StartDate.Before(*w.ResetAt) {
				t := *w.ResetAt
				dr.StartDate = &t
			}
		}
		return dr, nil
	case domain.ShareEntityLink:
		if _, err := s.lpbs.GetLinkByID(ctx, resolvedID); err != nil {
			return domain.DateRange{}, err
		}
		return s.lpbs.GetEntityDateRange(ctx, store.EntityEventLink, resolvedID)
	case domain.ShareEntityPixel:
		if _, err := s.lpbs.GetPixelByID(ctx, resolvedID); err != nil {
			return domain.DateRange{}, err
		}
		return s.lpbs.GetEntityDateRange(ctx, store.EntityEventPixel, resolvedID)
	default:
		return domain.DateRange{}, domain.ErrNotFound
	}
}

// GetSharedBoard returns the live board authorized by tok, filtering out any entities not in tok's scoped ID lists.
func (s *Service) GetSharedBoard(ctx context.Context, tok domain.ShareTokenPayload) (domain.Board, error) {
	if err := s.requireLPBSStore(); err != nil {
		return domain.Board{}, err
	}
	if tok.EntityType != domain.ShareEntityBoard {
		return domain.Board{}, domain.ErrNotFound
	}
	if !IsSharedSectionAllowed(tok, "overview") {
		return domain.Board{}, domain.ErrForbidden
	}
	boardID := tok.EntityID
	if tok.BoardID != nil && *tok.BoardID != uuid.Nil {
		boardID = *tok.BoardID
	}
	if boardID == uuid.Nil {
		return domain.Board{}, domain.ErrNotFound
	}
	board, err := s.lpbs.GetBoardByID(ctx, boardID)
	if err != nil {
		return domain.Board{}, err
	}

	allowedW := make(map[uuid.UUID]bool, len(tok.WebsiteIDs))
	for _, id := range tok.WebsiteIDs {
		allowedW[id] = true
	}
	allowedL := make(map[uuid.UUID]bool, len(tok.LinkIDs))
	for _, id := range tok.LinkIDs {
		allowedL[id] = true
	}
	allowedP := make(map[uuid.UUID]bool, len(tok.PixelIDs))
	for _, id := range tok.PixelIDs {
		allowedP[id] = true
	}

	if board.Parameters.WebsiteID != nil && !allowedW[*board.Parameters.WebsiteID] {
		board.Parameters.WebsiteID = nil
	}
	if board.Parameters.LinkID != nil && !allowedL[*board.Parameters.LinkID] {
		board.Parameters.LinkID = nil
	}
	if board.Parameters.PixelID != nil && !allowedP[*board.Parameters.PixelID] {
		board.Parameters.PixelID = nil
	}
	componentCount := 0
	for ri := range board.Parameters.Rows {
		for ci := range board.Parameters.Rows[ri].Columns {
			comp := board.Parameters.Rows[ri].Columns[ci].Component
			if comp == nil {
				continue
			}
			if componentCount >= domain.MaxBoardComponents {
				board.Parameters.Rows[ri].Columns[ci].Component = nil
				continue
			}
			componentCount++
			if comp.WebsiteID != nil && !allowedW[*comp.WebsiteID] {
				comp.WebsiteID = nil
			}
			if comp.EntityID != nil {
				id := *comp.EntityID
				if !allowedW[id] && !allowedL[id] && !allowedP[id] {
					comp.EntityID = nil
				}
			}
		}
	}
	return board, nil
}

// GetSharedEntityName returns the display name and domain/slug for a verified share entity.
func (s *Service) GetSharedEntityName(ctx context.Context, entityType domain.ShareEntityType, entityID uuid.UUID) (string, string, error) {
	if err := s.requireLPBSStore(); err != nil {
		return "", "", err
	}
	if !entityType.IsValid() || entityID == uuid.Nil {
		return "", "", fmt.Errorf("%w: valid entityType and entityId are required", domain.ErrValidation)
	}
	switch entityType {
	case domain.ShareEntityWebsite:
		w, err := s.store.GetWebsiteByID(ctx, entityID)
		if err != nil {
			return "", "", err
		}
		return w.Name, w.Domain, nil
	case domain.ShareEntityLink:
		l, err := s.lpbs.GetLinkByID(ctx, entityID)
		if err != nil {
			return "", "", err
		}
		return l.Name, l.Slug, nil
	case domain.ShareEntityPixel:
		px, err := s.lpbs.GetPixelByID(ctx, entityID)
		if err != nil {
			return "", "", err
		}
		return px.Name, px.Slug, nil
	case domain.ShareEntityBoard:
		b, err := s.lpbs.GetBoardByID(ctx, entityID)
		if err != nil {
			return "", "", err
		}
		return b.Name, "", nil
	default:
		return "", "", fmt.Errorf("%w: invalid share entityType %q", domain.ErrValidation, entityType)
	}
}
