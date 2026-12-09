package service

import (
	"context"
	"fmt"
	"net/url"
	"strings"
	"time"

	"github.com/crueber/fathom/internal/domain"
	"github.com/google/uuid"
)

// ListAccessibleWebsites returns all websites visible to the principal with workspace context and pin state.
func (s *Service) ListAccessibleWebsites(ctx context.Context, p domain.Principal) ([]domain.AccessibleWebsite, error) {
	items, err := s.store.ListAccessibleWebsites(ctx, p.User.ID, IsAdmin(p))
	if err != nil {
		return nil, err
	}
	if p.User.Role == domain.RoleViewOnly && !IsAdmin(p) {
		for i := range items {
			items[i].CanManage = false
			items[i].EffectiveRole = string(domain.TeamRoleViewOnly)
		}
	}
	return items, nil
}

// ListAllWebsitesAdmin returns every website in the system (admin browser sessions only).
func (s *Service) ListAllWebsitesAdmin(ctx context.Context, p domain.Principal) ([]domain.Website, error) {
	if err := requireAdmin(p); err != nil {
		return nil, err
	}
	return s.store.ListAllWebsites(ctx)
}

// ListTeamWebsites returns all websites owned by teamID if the principal can access the team.
func (s *Service) ListTeamWebsites(ctx context.Context, p domain.Principal, teamID uuid.UUID) ([]domain.Website, error) {
	if _, err := s.resolveTeamAccess(ctx, p, teamID); err != nil {
		return nil, err
	}
	return s.store.ListWebsitesByTeam(ctx, teamID)
}

// CreateWebsite creates a personal or team-owned website.
func (s *Service) CreateWebsite(ctx context.Context, p domain.Principal, name, domainName string, teamID *uuid.UUID) (domain.Website, error) {
	name = strings.TrimSpace(name)
	if name == "" || len(name) > 120 {
		return domain.Website{}, fmt.Errorf("%w: website name must be 1..120 characters", domain.ErrValidation)
	}
	normDomain, err := normalizeWebsiteDomain(domainName)
	if err != nil {
		return domain.Website{}, err
	}

	if teamID != nil {
		ta, err := s.resolveTeamAccess(ctx, p, *teamID)
		if err != nil {
			return domain.Website{}, err
		}
		if !ta.canWrite {
			return domain.Website{}, domain.ErrForbidden
		}
	} else if !CanCreatePersonalWebsite(p) {
		return domain.Website{}, domain.ErrForbidden
	}

	now := s.now()
	w := domain.Website{
		ID:        uuid.New(),
		Name:      name,
		Domain:    normDomain,
		CreatedBy: p.User.ID,
		CreatedAt: now,
		UpdatedAt: now,
	}
	if teamID != nil {
		tid := *teamID
		w.TeamID = &tid
	} else {
		uid := p.User.ID
		w.UserID = &uid
	}

	if err := s.store.CreateWebsite(ctx, w); err != nil {
		return domain.Website{}, err
	}
	return w, nil
}

// GetWebsite returns website details with effective role/manage flags, or domain.ErrNotFound when unauthorized.
func (s *Service) GetWebsite(ctx context.Context, p domain.Principal, websiteID uuid.UUID) (domain.AccessibleWebsite, error) {
	wa, err := s.resolveWebsiteAccess(ctx, p, websiteID)
	if err != nil {
		return domain.AccessibleWebsite{}, err
	}

	pinned := false
	accessible, err := s.store.ListAccessibleWebsites(ctx, p.User.ID, IsAdmin(p))
	if err == nil {
		for _, item := range accessible {
			if item.Website.ID == websiteID {
				pinned = item.Pinned
				break
			}
		}
	}

	return domain.AccessibleWebsite{
		Website:       wa.website,
		WorkspaceType: wa.workspaceType,
		TeamName:      wa.teamName,
		EffectiveRole: wa.effectiveRole,
		CanManage:     wa.canManage,
		Pinned:        pinned,
	}, nil
}

// UpdateWebsite updates a website's display name and domain when the caller has manage permissions.
func (s *Service) UpdateWebsite(ctx context.Context, p domain.Principal, websiteID uuid.UUID, name, domainName string) (domain.Website, error) {
	wa, err := s.resolveWebsiteAccess(ctx, p, websiteID)
	if err != nil {
		return domain.Website{}, err
	}
	if !wa.canManage {
		return domain.Website{}, domain.ErrForbidden
	}

	name = strings.TrimSpace(name)
	if name == "" || len(name) > 120 {
		return domain.Website{}, fmt.Errorf("%w: website name must be 1..120 characters", domain.ErrValidation)
	}
	normDomain, err := normalizeWebsiteDomain(domainName)
	if err != nil {
		return domain.Website{}, err
	}

	now := s.now()
	if err := s.store.UpdateWebsite(ctx, websiteID, name, normDomain, now); err != nil {
		return domain.Website{}, err
	}
	wa.website.Name = name
	wa.website.Domain = normDomain
	wa.website.UpdatedAt = now
	return wa.website, nil
}

// ResetWebsite deletes all analytical data for a website and updates its reset timestamp
// when the caller has manage permissions.
func (s *Service) ResetWebsite(ctx context.Context, p domain.Principal, websiteID uuid.UUID) error {
	wa, err := s.resolveWebsiteAccess(ctx, p, websiteID)
	if err != nil {
		return err
	}
	if !wa.canManage {
		return domain.ErrForbidden
	}

	now := s.now()
	if resetter, ok := s.store.(interface {
		ResetWebsiteData(ctx context.Context, websiteID uuid.UUID, resetAt time.Time) error
	}); ok {
		return resetter.ResetWebsiteData(ctx, websiteID, now)
	}
	return s.store.ResetWebsite(ctx, websiteID, now)
}

// TransferWebsite moves website ownership to a personal user or team workspace when the caller has manage permissions.
func (s *Service) TransferWebsite(ctx context.Context, p domain.Principal, websiteID uuid.UUID, newUserID, newTeamID *uuid.UUID) (domain.Website, error) {
	wa, err := s.resolveWebsiteAccess(ctx, p, websiteID)
	if err != nil {
		return domain.Website{}, err
	}
	if !wa.canManage {
		return domain.Website{}, domain.ErrForbidden
	}
	if (newUserID == nil) == (newTeamID == nil) {
		return domain.Website{}, fmt.Errorf("%w: exactly one of userId or teamId is required", domain.ErrValidation)
	}

	var targetUserID *uuid.UUID
	var targetTeamID *uuid.UUID
	if newTeamID != nil {
		if *newTeamID == uuid.Nil {
			return domain.Website{}, fmt.Errorf("%w: invalid teamId", domain.ErrValidation)
		}
		ta, err := s.resolveTeamAccess(ctx, p, *newTeamID)
		if err != nil {
			return domain.Website{}, err
		}
		if !IsAdmin(p) && !ta.canWrite {
			return domain.Website{}, domain.ErrForbidden
		}
		tid := *newTeamID
		targetTeamID = &tid
	} else {
		if *newUserID == uuid.Nil {
			return domain.Website{}, fmt.Errorf("%w: invalid userId", domain.ErrValidation)
		}
		if !IsAdmin(p) {
			if *newUserID != p.User.ID || !CanCreatePersonalWebsite(p) {
				return domain.Website{}, domain.ErrForbidden
			}
		} else {
			if _, err := s.store.GetUserByID(ctx, *newUserID); err != nil {
				return domain.Website{}, err
			}
		}
		uid := *newUserID
		targetUserID = &uid
	}

	now := s.now()
	if err := s.store.TransferWebsite(ctx, websiteID, targetUserID, targetTeamID, now); err != nil {
		return domain.Website{}, err
	}
	if s.lpbs != nil {
		if err := s.lpbs.DeleteSharesByEntity(ctx, domain.ShareEntityWebsite, websiteID); err != nil {
			return domain.Website{}, err
		}
	}
	s.InvalidateShareScopeCache()
	return s.store.GetWebsiteByID(ctx, websiteID)
}

// DeleteWebsite deletes a website when the caller has manage permissions.
func (s *Service) DeleteWebsite(ctx context.Context, p domain.Principal, websiteID uuid.UUID) error {
	wa, err := s.resolveWebsiteAccess(ctx, p, websiteID)
	if err != nil {
		return err
	}
	if !wa.canManage {
		return domain.ErrForbidden
	}
	if err := s.store.DeleteWebsite(ctx, websiteID); err != nil {
		return err
	}
	s.InvalidateShareScopeCache(websiteID)
	return nil
}

// SetWebsitePinned pins or unpins an accessible website for the caller.
func (s *Service) SetWebsitePinned(ctx context.Context, p domain.Principal, websiteID uuid.UUID, pinned bool) error {
	if _, err := s.resolveWebsiteAccess(ctx, p, websiteID); err != nil {
		return err
	}
	return s.store.SetWebsitePinned(ctx, p.User.ID, websiteID, pinned, s.now())
}

func normalizeWebsiteDomain(raw string) (string, error) {
	d := strings.TrimSpace(raw)
	if d == "" {
		return "", fmt.Errorf("%w: website domain is required", domain.ErrValidation)
	}
	if strings.Contains(d, "://") {
		u, err := url.Parse(d)
		if err != nil || u.Host == "" {
			return "", fmt.Errorf("%w: invalid website domain %q", domain.ErrValidation, raw)
		}
		d = u.Host
	} else {
		d = strings.TrimRight(d, "/")
	}
	d = strings.ToLower(strings.TrimSpace(d))
	if d == "" || len(d) > 253 || strings.ContainsAny(d, " \t\r\n/") {
		return "", fmt.Errorf("%w: invalid website domain %q", domain.ErrValidation, raw)
	}
	return d, nil
}
