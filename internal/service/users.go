package service

import (
	"context"
	"fmt"
	"strings"

	"github.com/crueber/fathom/internal/domain"
	"github.com/google/uuid"
)

// UpdateProfile updates the authenticated caller's display name, locale, and theme.
func (s *Service) UpdateProfile(ctx context.Context, p domain.Principal, displayName, locale, theme string) (domain.User, error) {
	displayName = strings.TrimSpace(displayName)
	if displayName == "" || len(displayName) > 120 {
		return domain.User{}, fmt.Errorf("%w: display name must be 1..120 characters", domain.ErrValidation)
	}

	locale = strings.TrimSpace(locale)
	if locale == "" {
		locale = p.User.Locale
	}
	switch locale {
	case "en-US", "ja-JP", "he-IL":
	default:
		return domain.User{}, fmt.Errorf("%w: unsupported locale %q", domain.ErrValidation, locale)
	}

	theme = strings.TrimSpace(strings.ToLower(theme))
	if theme == "" {
		theme = p.User.Theme
	}
	switch theme {
	case "dark", "light":
	default:
		return domain.User{}, fmt.Errorf("%w: unsupported theme %q", domain.ErrValidation, theme)
	}

	if err := s.store.UpdateUserProfile(ctx, p.User.ID, displayName, locale, theme, s.now()); err != nil {
		return domain.User{}, err
	}
	return s.store.GetUserByID(ctx, p.User.ID)
}

// ListUsers returns all provisioned users (admin browser sessions only).
func (s *Service) ListUsers(ctx context.Context, p domain.Principal) ([]domain.User, error) {
	if err := requireAdmin(p); err != nil {
		return nil, err
	}
	return s.store.ListUsers(ctx)
}

// GetUser retrieves a user profile (self or admin browser session).
func (s *Service) GetUser(ctx context.Context, p domain.Principal, userID uuid.UUID) (domain.User, error) {
	if p.User.ID != userID {
		if err := requireAdmin(p); err != nil {
			return domain.User{}, err
		}
	}
	return s.store.GetUserByID(ctx, userID)
}

// SetUserActive activates or deactivates a user account (admin browser sessions only).
func (s *Service) SetUserActive(ctx context.Context, p domain.Principal, userID uuid.UUID, active bool) (domain.User, error) {
	if err := requireAdmin(p); err != nil {
		return domain.User{}, err
	}
	if userID == p.User.ID && !active {
		return domain.User{}, fmt.Errorf("%w: cannot deactivate your own account", domain.ErrValidation)
	}

	if err := s.store.UpdateUserActive(ctx, userID, active, s.now()); err != nil {
		return domain.User{}, err
	}
	s.InvalidateShareScopeCache()
	if !active {
		if err := s.store.DeleteUserSessions(ctx, userID); err != nil {
			return domain.User{}, err
		}
	}
	return s.store.GetUserByID(ctx, userID)
}

// DeleteUser removes a user account (admin browser sessions only; prevents self-deletion).
func (s *Service) DeleteUser(ctx context.Context, p domain.Principal, userID uuid.UUID) error {
	if err := requireAdmin(p); err != nil {
		return err
	}
	if userID == p.User.ID {
		return fmt.Errorf("%w: cannot delete your own account", domain.ErrValidation)
	}
	if err := s.store.DeleteUser(ctx, userID); err != nil {
		return err
	}
	s.InvalidateShareScopeCache()
	return nil
}

// ListUserTeams lists teams belonging to userID (self or admin browser session).
func (s *Service) ListUserTeams(ctx context.Context, p domain.Principal, userID uuid.UUID) ([]domain.TeamWithRole, error) {
	if p.User.ID != userID {
		if err := requireAdmin(p); err != nil {
			return nil, err
		}
	}
	if _, err := s.store.GetUserByID(ctx, userID); err != nil {
		return nil, err
	}
	return s.store.ListTeamsByUser(ctx, userID)
}

// ListUserWebsites lists websites accessible to userID (self or admin browser session).
func (s *Service) ListUserWebsites(ctx context.Context, p domain.Principal, userID uuid.UUID) ([]domain.AccessibleWebsite, error) {
	if p.User.ID != userID {
		if err := requireAdmin(p); err != nil {
			return nil, err
		}
	}
	u, err := s.store.GetUserByID(ctx, userID)
	if err != nil {
		return nil, err
	}
	return s.store.ListAccessibleWebsites(ctx, userID, u.Role == domain.RoleAdmin)
}
