package service

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/crueber/fathom/internal/crypto"
	"github.com/crueber/fathom/internal/domain"
	"github.com/crueber/fathom/internal/oidc"
	"github.com/google/uuid"
)

// LoginResult captures the newly minted session cookie token, session record, and user.
type LoginResult struct {
	RawSessionToken string
	Session         domain.Session
	User            domain.User
}

// CreatedAPIKey pairs the persisted APIKey metadata with the one-time raw bearer token.
type CreatedAPIKey struct {
	APIKey domain.APIKey
	RawKey string
}

// CompleteOIDCLogin provisions or updates an OIDC user, syncs IdP global role and team memberships,
// and mints an opaque server-backed session.
func (s *Service) CompleteOIDCLogin(ctx context.Context, claims oidc.Claims, ip, ua string) (LoginResult, error) {
	if strings.TrimSpace(claims.Issuer) == "" || strings.TrimSpace(claims.Subject) == "" {
		return LoginResult{}, fmt.Errorf("%w: missing OIDC issuer or subject", domain.ErrUnauthorized)
	}

	settings, _, err := s.GetEffectiveOIDCSettings(ctx)
	if err != nil {
		return LoginResult{}, err
	}

	email := strings.TrimSpace(claims.Email)
	role, matchedRole := mapOIDCRole(claims.Groups, settings)
	bootstrapEmail := strings.TrimSpace(s.cfg.OIDCBootstrapEmail)
	if role != domain.RoleAdmin && bootstrapEmail != "" && email != "" && strings.EqualFold(email, bootstrapEmail) {
		role = domain.RoleAdmin
		matchedRole = true
	}
	if settings.RequireGroup && !matchedRole {
		return LoginResult{}, fmt.Errorf("%w: user does not belong to an authorized OIDC group", domain.ErrForbidden)
	}
	if !matchedRole {
		role = domain.RoleUser
	}

	username := strings.TrimSpace(claims.Username)
	if username == "" {
		if email != "" {
			username = email
		} else {
			username = strings.TrimSpace(claims.Subject)
		}
	}
	displayName := strings.TrimSpace(claims.DisplayName)
	if displayName == "" {
		displayName = username
	}
	groups := slices.Clone(claims.Groups)
	if groups == nil {
		groups = []string{}
	}

	now := s.now()
	user, err := s.store.GetUserByOIDC(ctx, claims.Issuer, claims.Subject)
	if errors.Is(err, domain.ErrNotFound) {
		if !settings.AutoProvision {
			return LoginResult{}, fmt.Errorf("%w: OIDC auto-provisioning is disabled", domain.ErrForbidden)
		}

		uniqueUsername, err := s.resolveUniqueUsername(ctx, username, claims.Issuer, claims.Subject, uuid.Nil)
		if err != nil {
			return LoginResult{}, err
		}

		user = domain.User{
			ID:          uuid.New(),
			OIDCIssuer:  claims.Issuer,
			OIDCSubject: claims.Subject,
			Username:    uniqueUsername,
			Email:       email,
			DisplayName: displayName,
			Role:        role,
			OIDCGroups:  groups,
			Locale:      s.cfg.DefaultLocale,
			Theme:       "dark",
			IsActive:    true,
			LastLoginAt: &now,
			CreatedAt:   now,
			UpdatedAt:   now,
		}
		if err := s.store.CreateUser(ctx, user); err != nil {
			return LoginResult{}, err
		}
	} else if err != nil {
		return LoginResult{}, err
	} else {
		if !user.IsActive {
			return LoginResult{}, fmt.Errorf("%w: user account is inactive", domain.ErrForbidden)
		}

		// Protect the sole active global admin from accidental demotion on transient/empty role claims.
		if user.Role == domain.RoleAdmin && !matchedRole && role != domain.RoleAdmin {
			sole, err := s.isSoleActiveAdmin(ctx, user.ID)
			if err != nil {
				return LoginResult{}, err
			}
			if sole {
				role = domain.RoleAdmin
			}
		}

		uniqueUsername, err := s.resolveUniqueUsername(ctx, username, claims.Issuer, claims.Subject, user.ID)
		if err != nil {
			return LoginResult{}, err
		}

		user.Username = uniqueUsername
		user.Email = email
		user.DisplayName = displayName
		user.Role = role
		user.OIDCGroups = groups
		user.LastLoginAt = &now
		user.UpdatedAt = now
		if err := s.store.UpdateUserLogin(ctx, user); err != nil {
			return LoginResult{}, err
		}
	}

	desiredTeamIDs, err := s.ensureOIDCTeamsForGroups(ctx, claims.Groups, settings.TeamPrefix, now)
	if err != nil {
		return LoginResult{}, err
	}
	if err := s.store.SyncUserOIDCTeams(ctx, user.ID, desiredTeamIDs, now); err != nil {
		return LoginResult{}, err
	}

	rawToken, err := crypto.RandomHex(32)
	if err != nil {
		return LoginResult{}, err
	}
	csrfToken, err := crypto.RandomHex(32)
	if err != nil {
		return LoginResult{}, err
	}
	sessionHours := s.cfg.SessionHours
	if sessionHours <= 0 {
		sessionHours = 24
	}
	sess := domain.Session{
		ID:         uuid.New(),
		UserID:     user.ID,
		TokenHash:  crypto.SHA256Hex(rawToken),
		CSRFToken:  csrfToken,
		IPAddress:  ip,
		UserAgent:  ua,
		ExpiresAt:  now.Add(time.Duration(sessionHours) * time.Hour),
		CreatedAt:  now,
		LastSeenAt: now,
	}
	if err := s.store.CreateSession(ctx, sess); err != nil {
		return LoginResult{}, err
	}

	return LoginResult{
		RawSessionToken: rawToken,
		Session:         sess,
		User:            user,
	}, nil
}

func (s *Service) isSoleActiveAdmin(ctx context.Context, userID uuid.UUID) (bool, error) {
	users, err := s.store.ListUsers(ctx)
	if err != nil {
		return false, err
	}
	targetIsActiveAdmin := false
	otherActiveAdmins := 0
	for _, u := range users {
		if u.IsActive && u.Role == domain.RoleAdmin {
			if u.ID == userID {
				targetIsActiveAdmin = true
			} else {
				otherActiveAdmins++
			}
		}
	}
	return targetIsActiveAdmin && otherActiveAdmins == 0, nil
}

func mapOIDCRole(groups []string, settings domain.OIDCSettings) (domain.GlobalRole, bool) {
	if settings.AdminGroup != "" && slices.Contains(groups, settings.AdminGroup) {
		return domain.RoleAdmin, true
	}
	if settings.UserGroup != "" && slices.Contains(groups, settings.UserGroup) {
		return domain.RoleUser, true
	}
	if settings.ViewerGroup != "" && slices.Contains(groups, settings.ViewerGroup) {
		return domain.RoleViewOnly, true
	}
	return "", false
}

func (s *Service) resolveUniqueUsername(ctx context.Context, base, issuer, subject string, selfID uuid.UUID) (string, error) {
	existing, err := s.store.GetUserByUsername(ctx, base)
	if errors.Is(err, domain.ErrNotFound) || (err == nil && existing.ID == selfID) {
		return base, nil
	}
	if err != nil {
		return "", err
	}

	suffix := crypto.SHA256Hex(issuer + "|" + subject)[:6]
	candidate := base + "-" + suffix
	existing, err = s.store.GetUserByUsername(ctx, candidate)
	if errors.Is(err, domain.ErrNotFound) || (err == nil && existing.ID == selfID) {
		return candidate, nil
	}
	if err != nil {
		return "", err
	}

	randSuffix, err := crypto.RandomHex(4)
	if err != nil {
		return "", err
	}
	return base + "-" + randSuffix, nil
}

func (s *Service) ensureOIDCTeamsForGroups(ctx context.Context, groups []string, prefix string, now time.Time) ([]uuid.UUID, error) {
	if prefix == "" {
		return nil, nil
	}

	seen := make(map[string]struct{})
	var desired []uuid.UUID
	for _, g := range groups {
		if !strings.HasPrefix(g, prefix) {
			continue
		}
		if _, dup := seen[g]; dup {
			continue
		}
		seen[g] = struct{}{}

		teamName := strings.TrimSpace(strings.TrimPrefix(g, prefix))
		if teamName == "" {
			teamName = g
		}
		accessCode, err := crypto.GenerateAccessCode()
		if err != nil {
			return nil, err
		}
		team, err := s.store.EnsureOIDCTeam(ctx, domain.Team{
			ID:         uuid.New(),
			Name:       teamName,
			AccessCode: accessCode,
			OIDCGroup:  g,
			CreatedAt:  now,
			UpdatedAt:  now,
		})
		if err != nil {
			return nil, err
		}
		desired = append(desired, team.ID)
	}
	return desired, nil
}

// AuthenticateSession verifies an opaque session cookie token, checking expiration and active status.
func (s *Service) AuthenticateSession(ctx context.Context, rawToken string) (domain.Principal, error) {
	rawToken = strings.TrimSpace(rawToken)
	if rawToken == "" {
		return domain.Principal{}, domain.ErrUnauthorized
	}

	sess, err := s.store.GetSessionByTokenHash(ctx, crypto.SHA256Hex(rawToken))
	if errors.Is(err, domain.ErrNotFound) {
		return domain.Principal{}, domain.ErrUnauthorized
	}
	if err != nil {
		return domain.Principal{}, err
	}

	now := s.now()
	if !sess.ExpiresAt.After(now) {
		_ = s.store.DeleteSession(ctx, sess.ID)
		return domain.Principal{}, domain.ErrUnauthorized
	}

	user, err := s.store.GetUserByID(ctx, sess.UserID)
	if errors.Is(err, domain.ErrNotFound) {
		return domain.Principal{}, domain.ErrUnauthorized
	}
	if err != nil {
		return domain.Principal{}, err
	}
	if !user.IsActive {
		return domain.Principal{}, domain.ErrUnauthorized
	}

	_ = s.store.TouchSession(ctx, sess.ID, now)
	return domain.Principal{
		User:       user,
		AuthMethod: domain.AuthSession,
		SessionID:  sess.ID,
		CSRFToken:  sess.CSRFToken,
	}, nil
}

// AuthenticateAPIKey verifies a fathom_* bearer API key, checking prefix, expiration, and active status.
func (s *Service) AuthenticateAPIKey(ctx context.Context, rawKey string) (domain.Principal, error) {
	rawKey = strings.TrimSpace(rawKey)
	if !strings.HasPrefix(rawKey, "fathom_") {
		return domain.Principal{}, domain.ErrUnauthorized
	}

	key, err := s.store.GetAPIKeyByHash(ctx, crypto.SHA256Hex(rawKey))
	if errors.Is(err, domain.ErrNotFound) {
		return domain.Principal{}, domain.ErrUnauthorized
	}
	if err != nil {
		return domain.Principal{}, err
	}

	now := s.now()
	if key.ExpiresAt != nil && !key.ExpiresAt.After(now) {
		return domain.Principal{}, domain.ErrUnauthorized
	}

	user, err := s.store.GetUserByID(ctx, key.UserID)
	if errors.Is(err, domain.ErrNotFound) {
		return domain.Principal{}, domain.ErrUnauthorized
	}
	if err != nil {
		return domain.Principal{}, err
	}
	if !user.IsActive {
		return domain.Principal{}, domain.ErrUnauthorized
	}

	_ = s.store.TouchAPIKey(ctx, key.ID, now)
	return domain.Principal{
		User:       user,
		AuthMethod: domain.AuthAPIKey,
		APIKeyID:   key.ID,
	}, nil
}

// Logout terminates an active browser session.
func (s *Service) Logout(ctx context.Context, sessionID uuid.UUID) error {
	if sessionID == uuid.Nil {
		return nil
	}
	return s.store.DeleteSession(ctx, sessionID)
}

// CreateAPIKey mints a new personal bearer API key for a browser-authenticated principal.
func (s *Service) CreateAPIKey(ctx context.Context, p domain.Principal, name string, expiresAt *time.Time) (CreatedAPIKey, error) {
	if p.AuthMethod == domain.AuthAPIKey {
		return CreatedAPIKey{}, domain.ErrForbidden
	}
	name = strings.TrimSpace(name)
	if name == "" || len(name) > 100 {
		return CreatedAPIKey{}, fmt.Errorf("%w: API key name must be 1..100 characters", domain.ErrValidation)
	}
	now := s.now()
	if expiresAt != nil && !expiresAt.After(now) {
		return CreatedAPIKey{}, fmt.Errorf("%w: expiration must be in the future", domain.ErrValidation)
	}

	raw, prefix, hash, err := crypto.GenerateAPIKey()
	if err != nil {
		return CreatedAPIKey{}, err
	}
	key := domain.APIKey{
		ID:        uuid.New(),
		UserID:    p.User.ID,
		Name:      name,
		KeyPrefix: prefix,
		KeyHash:   hash,
		ExpiresAt: expiresAt,
		CreatedAt: now,
	}
	if err := s.store.CreateAPIKey(ctx, key); err != nil {
		return CreatedAPIKey{}, err
	}
	return CreatedAPIKey{APIKey: key, RawKey: raw}, nil
}

// ListAPIKeys lists personal API keys belonging to the caller (forbidden when authenticated via API key).
func (s *Service) ListAPIKeys(ctx context.Context, p domain.Principal) ([]domain.APIKey, error) {
	if p.AuthMethod == domain.AuthAPIKey {
		return nil, domain.ErrForbidden
	}
	return s.store.ListAPIKeysByUser(ctx, p.User.ID)
}

// DeleteAPIKey revokes one of the caller's personal API keys (forbidden when authenticated via API key).
func (s *Service) DeleteAPIKey(ctx context.Context, p domain.Principal, keyID uuid.UUID) error {
	if p.AuthMethod == domain.AuthAPIKey {
		return domain.ErrForbidden
	}
	return s.store.DeleteAPIKey(ctx, keyID, p.User.ID)
}
