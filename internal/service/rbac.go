package service

import (
	"context"
	"errors"

	"github.com/crueber/fathom/internal/domain"
	"github.com/google/uuid"
)

// IsAdmin reports whether the principal has the global admin role.
func IsAdmin(p domain.Principal) bool {
	return p.User.Role == domain.RoleAdmin
}

// CanCreatePersonalWebsite reports whether the principal may create personal websites.
func CanCreatePersonalWebsite(p domain.Principal) bool {
	return p.User.Role == domain.RoleAdmin || p.User.Role == domain.RoleUser
}

// CanCreateTeam reports whether the principal may create a new team.
func CanCreateTeam(p domain.Principal) bool {
	return p.User.Role == domain.RoleAdmin || p.User.Role == domain.RoleUser
}

// requireAdmin enforces global admin privileges and rejects programmatic API keys on admin routes.
func requireAdmin(p domain.Principal) error {
	if p.AuthMethod == domain.AuthAPIKey {
		return domain.ErrForbidden
	}
	if !IsAdmin(p) {
		return domain.ErrForbidden
	}
	return nil
}

type teamAccess struct {
	team      domain.Team
	role      domain.TeamRole
	isMember  bool
	canManage bool
	canWrite  bool
}

// resolveTeamAccess enforces default-deny team visibility (returning domain.ErrNotFound when unauthorized).
func (s *Service) resolveTeamAccess(ctx context.Context, p domain.Principal, teamID uuid.UUID) (teamAccess, error) {
	team, err := s.store.GetTeamByID(ctx, teamID)
	if err != nil {
		return teamAccess{}, err
	}

	member, err := s.store.GetTeamMember(ctx, teamID, p.User.ID)
	if err == nil {
		role := member.Role
		canManage := IsAdmin(p) || role == domain.TeamRoleOwner || role == domain.TeamRoleManager
		canWrite := canManage || role == domain.TeamRoleMember
		if p.User.Role == domain.RoleViewOnly {
			role = domain.TeamRoleViewOnly
			canManage = false
			canWrite = false
		}
		return teamAccess{
			team:      team,
			role:      role,
			isMember:  true,
			canManage: canManage,
			canWrite:  canWrite,
		}, nil
	}
	if !errors.Is(err, domain.ErrNotFound) {
		return teamAccess{}, err
	}

	if IsAdmin(p) {
		return teamAccess{
			team:      team,
			role:      domain.TeamRoleOwner,
			isMember:  false,
			canManage: true,
			canWrite:  true,
		}, nil
	}

	return teamAccess{}, domain.ErrNotFound
}

type websiteAccess struct {
	website       domain.Website
	workspaceType string
	teamName      string
	effectiveRole string
	canManage     bool
	canWrite      bool
}

// resolveWebsiteAccess enforces default-deny website visibility (returning domain.ErrNotFound when unauthorized).
func (s *Service) resolveWebsiteAccess(ctx context.Context, p domain.Principal, websiteID uuid.UUID) (websiteAccess, error) {
	w, err := s.store.GetWebsiteByID(ctx, websiteID)
	if err != nil {
		return websiteAccess{}, err
	}

	if w.TeamID != nil {
		ta, err := s.resolveTeamAccess(ctx, p, *w.TeamID)
		if err != nil {
			return websiteAccess{}, err
		}
		effRole := string(ta.role)
		if !ta.isMember && IsAdmin(p) {
			effRole = string(domain.RoleAdmin)
		}
		return websiteAccess{
			website:       w,
			workspaceType: "team",
			teamName:      ta.team.Name,
			effectiveRole: effRole,
			canManage:     ta.canManage,
			canWrite:      ta.canWrite,
		}, nil
	}

	if w.UserID != nil && *w.UserID == p.User.ID {
		isViewOnly := p.User.Role == domain.RoleViewOnly
		effRole := "owner"
		if isViewOnly {
			effRole = string(domain.TeamRoleViewOnly)
		}
		return websiteAccess{
			website:       w,
			workspaceType: "personal",
			effectiveRole: effRole,
			canManage:     !isViewOnly,
			canWrite:      !isViewOnly,
		}, nil
	}
	if IsAdmin(p) {
		return websiteAccess{
			website:       w,
			workspaceType: "personal",
			effectiveRole: string(domain.RoleAdmin),
			canManage:     true,
			canWrite:      true,
		}, nil
	}

	return websiteAccess{}, domain.ErrNotFound
}
