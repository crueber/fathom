package service

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/crueber/fathom/internal/crypto"
	"github.com/crueber/fathom/internal/domain"
	"github.com/google/uuid"
)

// CreateTeam creates a locally managed team with the caller as team-owner.
func (s *Service) CreateTeam(ctx context.Context, p domain.Principal, name string) (domain.Team, error) {
	if !CanCreateTeam(p) {
		return domain.Team{}, domain.ErrForbidden
	}
	name = strings.TrimSpace(name)
	if name == "" || len(name) > 120 {
		return domain.Team{}, fmt.Errorf("%w: team name must be 1..120 characters", domain.ErrValidation)
	}

	accessCode, err := crypto.GenerateAccessCode()
	if err != nil {
		return domain.Team{}, err
	}
	now := s.now()
	team := domain.Team{
		ID:         uuid.New(),
		Name:       name,
		AccessCode: accessCode,
		CreatedAt:  now,
		UpdatedAt:  now,
	}
	if err := s.store.CreateTeam(ctx, team, p.User.ID, uuid.New(), "local", now); err != nil {
		return domain.Team{}, err
	}
	return team, nil
}

// ListMyTeams returns teams the principal belongs to along with membership roles and counts.
func (s *Service) ListMyTeams(ctx context.Context, p domain.Principal) ([]domain.TeamWithRole, error) {
	return s.store.ListTeamsByUser(ctx, p.User.ID)
}

// ListAllTeamsAdmin returns all teams in the system (admin browser sessions only).
func (s *Service) ListAllTeamsAdmin(ctx context.Context, p domain.Principal) ([]domain.TeamWithRole, error) {
	if err := requireAdmin(p); err != nil {
		return nil, err
	}
	return s.store.ListAllTeams(ctx)
}

// GetTeam returns team details and caller role if authorized, or domain.ErrNotFound otherwise.
func (s *Service) GetTeam(ctx context.Context, p domain.Principal, teamID uuid.UUID) (domain.TeamWithRole, error) {
	ta, err := s.resolveTeamAccess(ctx, p, teamID)
	if err != nil {
		return domain.TeamWithRole{}, err
	}

	members, err := s.store.ListTeamMembers(ctx, teamID)
	if err != nil {
		return domain.TeamWithRole{}, err
	}
	websites, err := s.store.ListWebsitesByTeam(ctx, teamID)
	if err != nil {
		return domain.TeamWithRole{}, err
	}

	source := "local"
	if ta.isMember {
		if m, err := s.store.GetTeamMember(ctx, teamID, p.User.ID); err == nil && m.Source != "" {
			source = m.Source
		}
	} else if ta.team.OIDCGroup != "" {
		source = "oidc"
	}

	return domain.TeamWithRole{
		Team:         ta.team,
		Role:         ta.role,
		Source:       source,
		MemberCount:  len(members),
		WebsiteCount: len(websites),
	}, nil
}

// JoinTeamByAccessCode adds the caller to a team matching accessCode (idempotent if already a member).
func (s *Service) JoinTeamByAccessCode(ctx context.Context, p domain.Principal, accessCode string) (domain.Team, error) {
	code := strings.TrimSpace(accessCode)
	if code == "" {
		return domain.Team{}, fmt.Errorf("%w: access code is required", domain.ErrValidation)
	}

	team, err := s.store.GetTeamByAccessCode(ctx, code)
	if err != nil {
		return domain.Team{}, err
	}
	if team.OIDCGroup != "" && !IsAdmin(p) {
		return domain.Team{}, fmt.Errorf("%w: OIDC-managed teams cannot be joined via access code", domain.ErrForbidden)
	}

	if _, err := s.store.GetTeamMember(ctx, team.ID, p.User.ID); err == nil {
		return team, nil
	} else if !errors.Is(err, domain.ErrNotFound) {
		return domain.Team{}, err
	}

	role := domain.TeamRoleMember
	if p.User.Role == domain.RoleViewOnly {
		role = domain.TeamRoleViewOnly
	}
	now := s.now()
	err = s.store.CreateTeamMember(ctx, domain.TeamMember{
		ID:        uuid.New(),
		TeamID:    team.ID,
		UserID:    p.User.ID,
		Role:      role,
		Source:    "local",
		CreatedAt: now,
		UpdatedAt: now,
	})
	if errors.Is(err, domain.ErrConflict) {
		return team, nil
	}
	if err != nil {
		return domain.Team{}, err
	}
	return team, nil
}

// UpdateTeam updates a team's name and optionally rotates its invite access code.
func (s *Service) UpdateTeam(ctx context.Context, p domain.Principal, teamID uuid.UUID, name string, regenerateAccessCode bool) (domain.Team, error) {
	ta, err := s.resolveTeamAccess(ctx, p, teamID)
	if err != nil {
		return domain.Team{}, err
	}
	if !ta.canManage {
		return domain.Team{}, domain.ErrForbidden
	}

	name = strings.TrimSpace(name)
	if name == "" || len(name) > 120 {
		return domain.Team{}, fmt.Errorf("%w: team name must be 1..120 characters", domain.ErrValidation)
	}

	accessCode := ta.team.AccessCode
	if regenerateAccessCode {
		accessCode, err = crypto.GenerateAccessCode()
		if err != nil {
			return domain.Team{}, err
		}
	}

	now := s.now()
	if err := s.store.UpdateTeam(ctx, teamID, name, accessCode, now); err != nil {
		return domain.Team{}, err
	}
	ta.team.Name = name
	ta.team.AccessCode = accessCode
	ta.team.UpdatedAt = now
	return ta.team, nil
}

// DeleteTeam deletes a team (restricted to team-owner or global admin).
func (s *Service) DeleteTeam(ctx context.Context, p domain.Principal, teamID uuid.UUID) error {
	ta, err := s.resolveTeamAccess(ctx, p, teamID)
	if err != nil {
		return err
	}
	if !IsAdmin(p) && ta.role != domain.TeamRoleOwner {
		return domain.ErrForbidden
	}
	if err := s.store.DeleteTeam(ctx, teamID); err != nil {
		return err
	}
	s.InvalidateShareScopeCache()
	return nil
}

// ListTeamMembers returns all members of a team visible to the principal.
func (s *Service) ListTeamMembers(ctx context.Context, p domain.Principal, teamID uuid.UUID) ([]domain.TeamMember, error) {
	if _, err := s.resolveTeamAccess(ctx, p, teamID); err != nil {
		return nil, err
	}
	return s.store.ListTeamMembers(ctx, teamID)
}

// AddTeamMember adds a new local team member, rejecting duplicates with ErrConflict (409).
func (s *Service) AddTeamMember(ctx context.Context, p domain.Principal, teamID, userID uuid.UUID, role domain.TeamRole) (domain.TeamMember, error) {
	ta, err := s.resolveTeamAccess(ctx, p, teamID)
	if err != nil {
		return domain.TeamMember{}, err
	}
	if !ta.canManage {
		return domain.TeamMember{}, domain.ErrForbidden
	}
	if !role.IsValid() {
		return domain.TeamMember{}, fmt.Errorf("%w: invalid team role", domain.ErrValidation)
	}
	if role == domain.TeamRoleOwner && !IsAdmin(p) && ta.role != domain.TeamRoleOwner {
		return domain.TeamMember{}, domain.ErrForbidden
	}

	if _, err := s.store.GetUserByID(ctx, userID); err != nil {
		return domain.TeamMember{}, err
	}

	now := s.now()
	if err := s.store.CreateTeamMember(ctx, domain.TeamMember{
		ID:        uuid.New(),
		TeamID:    teamID,
		UserID:    userID,
		Role:      role,
		Source:    "local",
		CreatedAt: now,
		UpdatedAt: now,
	}); err != nil {
		return domain.TeamMember{}, err
	}
	return s.store.GetTeamMember(ctx, teamID, userID)
}

// SearchTeamMemberCandidates returns active non-member users matching query for team member autocomplete.
func (s *Service) SearchTeamMemberCandidates(ctx context.Context, p domain.Principal, teamID uuid.UUID, query string, limit int) ([]domain.TeamMemberCandidate, error) {
	ta, err := s.resolveTeamAccess(ctx, p, teamID)
	if err != nil {
		return nil, err
	}
	if !ta.canManage {
		return nil, domain.ErrForbidden
	}
	if limit <= 0 {
		limit = 10
	} else if limit > 20 {
		limit = 20
	}
	q := domain.TruncateRunes(strings.TrimSpace(query), 120)

	users, err := s.store.SearchUsersForTeam(ctx, teamID, q, limit)
	if err != nil {
		return nil, err
	}
	out := make([]domain.TeamMemberCandidate, 0, len(users))
	for _, u := range users {
		out = append(out, domain.TeamMemberCandidate{
			ID:          u.ID,
			Username:    u.Username,
			Email:       u.Email,
			DisplayName: u.DisplayName,
		})
	}
	return out, nil
}

// AddTeamMemberByIdentifier adds a team member either by selected user UUID or by exact email/username/display name.
func (s *Service) AddTeamMemberByIdentifier(ctx context.Context, p domain.Principal, teamID uuid.UUID, rawUserID, rawIdentifier string, role domain.TeamRole) (domain.TeamMember, error) {
	ta, err := s.resolveTeamAccess(ctx, p, teamID)
	if err != nil {
		return domain.TeamMember{}, err
	}
	if !ta.canManage {
		return domain.TeamMember{}, domain.ErrForbidden
	}
	if !role.IsValid() {
		return domain.TeamMember{}, fmt.Errorf("%w: invalid team role", domain.ErrValidation)
	}
	if role == domain.TeamRoleOwner && !IsAdmin(p) && ta.role != domain.TeamRoleOwner {
		return domain.TeamMember{}, domain.ErrForbidden
	}

	rawUserID = strings.TrimSpace(rawUserID)
	if rawUserID != "" {
		uid, err := uuid.Parse(rawUserID)
		if err != nil {
			return domain.TeamMember{}, fmt.Errorf("%w: invalid userId", domain.ErrValidation)
		}
		return s.AddTeamMember(ctx, p, teamID, uid, role)
	}

	ident := domain.TruncateRunes(strings.TrimSpace(rawIdentifier), 160)
	if ident == "" {
		return domain.TeamMember{}, fmt.Errorf("%w: member identifier is required", domain.ErrValidation)
	}
	if uid, err := uuid.Parse(ident); err == nil {
		return s.AddTeamMember(ctx, p, teamID, uid, role)
	}

	existingMembers, err := s.store.ListTeamMembers(ctx, teamID)
	if err != nil {
		return domain.TeamMember{}, err
	}
	for _, m := range existingMembers {
		if (m.Email != "" && strings.EqualFold(m.Email, ident)) ||
			strings.EqualFold(m.Username, ident) ||
			(m.DisplayName != "" && strings.EqualFold(m.DisplayName, ident)) {
			return domain.TeamMember{}, domain.ErrConflict
		}
	}

	candidates, err := s.store.SearchUsersForTeam(ctx, teamID, ident, 20)
	if err != nil {
		return domain.TeamMember{}, err
	}

	matchers := []func(domain.User) bool{
		func(u domain.User) bool { return u.Email != "" && strings.EqualFold(u.Email, ident) },
		func(u domain.User) bool { return strings.EqualFold(u.Username, ident) },
		func(u domain.User) bool { return u.DisplayName != "" && strings.EqualFold(u.DisplayName, ident) },
	}
	for _, matchFn := range matchers {
		var matched domain.User
		var count int
		for _, u := range candidates {
			if matchFn(u) {
				matched = u
				count++
			}
		}
		if count == 1 {
			return s.AddTeamMember(ctx, p, teamID, matched.ID, role)
		}
		if count > 1 {
			return domain.TeamMember{}, fmt.Errorf("%w: ambiguous member identifier", domain.ErrValidation)
		}
	}

	if len(candidates) == 0 {
		return domain.TeamMember{}, domain.ErrNotFound
	}
	return domain.TeamMember{}, fmt.Errorf("%w: select a user from suggestions or enter an exact email or username", domain.ErrValidation)
}

// UpdateTeamMemberRole updates an existing member's team role, enforcing last-owner protection.
func (s *Service) UpdateTeamMemberRole(ctx context.Context, p domain.Principal, teamID, userID uuid.UUID, role domain.TeamRole) (domain.TeamMember, error) {
	ta, err := s.resolveTeamAccess(ctx, p, teamID)
	if err != nil {
		return domain.TeamMember{}, err
	}
	if !ta.canManage {
		return domain.TeamMember{}, domain.ErrForbidden
	}
	if !role.IsValid() {
		return domain.TeamMember{}, fmt.Errorf("%w: invalid team role", domain.ErrValidation)
	}

	target, err := s.store.GetTeamMember(ctx, teamID, userID)
	if err != nil {
		return domain.TeamMember{}, err
	}
	if !IsAdmin(p) && ta.role != domain.TeamRoleOwner && (role == domain.TeamRoleOwner || target.Role == domain.TeamRoleOwner) {
		return domain.TeamMember{}, domain.ErrForbidden
	}

	if target.Role == domain.TeamRoleOwner && role != domain.TeamRoleOwner {
		if err := s.ensureNotLastOwner(ctx, teamID); err != nil {
			return domain.TeamMember{}, err
		}
	}

	if err := s.store.UpdateTeamMemberRole(ctx, teamID, userID, role, s.now()); err != nil {
		return domain.TeamMember{}, err
	}
	s.InvalidateShareScopeCache()
	return s.store.GetTeamMember(ctx, teamID, userID)
}

// RemoveTeamMember removes a member (or lets a member leave), enforcing last-owner protection.
func (s *Service) RemoveTeamMember(ctx context.Context, p domain.Principal, teamID, userID uuid.UUID) error {
	ta, err := s.resolveTeamAccess(ctx, p, teamID)
	if err != nil {
		return err
	}
	if userID != p.User.ID && !ta.canManage {
		return domain.ErrForbidden
	}

	target, err := s.store.GetTeamMember(ctx, teamID, userID)
	if err != nil {
		return err
	}
	if userID != p.User.ID && !IsAdmin(p) && ta.role != domain.TeamRoleOwner && target.Role == domain.TeamRoleOwner {
		return domain.ErrForbidden
	}

	if target.Role == domain.TeamRoleOwner {
		if err := s.ensureNotLastOwner(ctx, teamID); err != nil {
			return err
		}
	}

	if err := s.store.DeleteTeamMember(ctx, teamID, userID); err != nil {
		return err
	}
	// Rotate team invite access code so a removed member cannot rejoin using an old code.
	newCode, err := crypto.GenerateAccessCode()
	if err != nil {
		return err
	}
	teamName := ta.team.Name
	if latestTeam, getErr := s.store.GetTeamByID(ctx, teamID); getErr == nil {
		teamName = latestTeam.Name
	}
	if err := s.store.UpdateTeam(ctx, teamID, teamName, newCode, s.now()); err != nil {
		return err
	}
	// Revoke shares on this team's entities created by the removed user.
	if s.lpbs != nil {
		if err := s.lpbs.DeleteTeamSharesByCreator(ctx, teamID, userID); err != nil {
			return err
		}
	}
	s.InvalidateShareScopeCache()
	return nil
}

func (s *Service) ensureNotLastOwner(ctx context.Context, teamID uuid.UUID) error {
	members, err := s.store.ListTeamMembers(ctx, teamID)
	if err != nil {
		return err
	}
	owners := 0
	for _, m := range members {
		if m.Role == domain.TeamRoleOwner {
			owners++
		}
	}
	if owners <= 1 {
		return fmt.Errorf("%w: cannot remove or demote the last team owner", domain.ErrConflict)
	}
	return nil
}
