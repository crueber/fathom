// Package domain defines core Fathom entities, OIDC identity structures, roles, and sentinel errors.
package domain

import (
	"errors"
	"time"

	"github.com/google/uuid"
)

// Sentinel errors mapped consistently across service, REST API, and UI layers.
var (
	ErrNotFound     = errors.New("not found")
	ErrUnauthorized = errors.New("unauthorized")
	ErrForbidden    = errors.New("forbidden")
	ErrConflict     = errors.New("conflict")
	ErrValidation   = errors.New("validation error")
	ErrRateLimited  = errors.New("rate limited")
)

// GlobalRole represents a user's system-wide role (owned by the OIDC IdP).
type GlobalRole string

const (
	RoleAdmin    GlobalRole = "admin"
	RoleUser     GlobalRole = "user"
	RoleViewOnly GlobalRole = "view-only"
)

// IsValid checks whether r is a supported global role.
func (r GlobalRole) IsValid() bool {
	return r == RoleAdmin || r == RoleUser || r == RoleViewOnly
}

// TeamRole represents a user's role within a team.
type TeamRole string

const (
	TeamRoleOwner    TeamRole = "team-owner"
	TeamRoleManager  TeamRole = "team-manager"
	TeamRoleMember   TeamRole = "team-member"
	TeamRoleViewOnly TeamRole = "team-view-only"
)

// IsValid checks whether r is a supported team role.
func (r TeamRole) IsValid() bool {
	return r == TeamRoleOwner || r == TeamRoleManager || r == TeamRoleMember || r == TeamRoleViewOnly
}

// AuthMethod distinguishes OIDC browser cookie sessions from programmatic API keys.
type AuthMethod string

const (
	AuthSession AuthMethod = "session"
	AuthAPIKey  AuthMethod = "api_key"
)

// Principal represents the authenticated actor for an incoming request.
type Principal struct {
	User       User
	AuthMethod AuthMethod
	SessionID  uuid.UUID
	CSRFToken  string
	APIKeyID   uuid.UUID
}

// User is a Fathom account provisioned and updated via OpenID Connect.
type User struct {
	ID          uuid.UUID
	OIDCIssuer  string
	OIDCSubject string
	Username    string
	Email       string
	DisplayName string
	Role        GlobalRole
	OIDCGroups  []string
	Locale      string
	Theme       string
	IsActive    bool
	LastLoginAt *time.Time
	CreatedAt   time.Time
	UpdatedAt   time.Time
}

// Session is an opaque server-backed browser session created after OIDC callback.
type Session struct {
	ID         uuid.UUID
	UserID     uuid.UUID
	TokenHash  string
	CSRFToken  string
	IPAddress  string
	UserAgent  string
	ExpiresAt  time.Time
	CreatedAt  time.Time
	LastSeenAt time.Time
}

// APIKey is a personal bearer token (fathom_*) for automation, CI, and /mcp.
type APIKey struct {
	ID         uuid.UUID
	UserID     uuid.UUID
	Name       string
	KeyPrefix  string
	KeyHash    string
	LastUsedAt *time.Time
	ExpiresAt  *time.Time
	CreatedAt  time.Time
}

// Team represents a workspace of websites (either locally managed or synced from an OIDC group).
type Team struct {
	ID         uuid.UUID
	Name       string
	AccessCode string
	OIDCGroup  string
	CreatedAt  time.Time
	UpdatedAt  time.Time
}

// TeamWithRole pairs a team with the caller's membership role and summary counts.
type TeamWithRole struct {
	Team         Team
	Role         TeamRole
	Source       string // "local" or "oidc"
	MemberCount  int
	WebsiteCount int
}

// TeamMember represents a user's membership in a team.
type TeamMember struct {
	ID          uuid.UUID
	TeamID      uuid.UUID
	UserID      uuid.UUID
	Username    string
	Email       string
	DisplayName string
	Role        TeamRole
	Source      string // "local" or "oidc"
	CreatedAt   time.Time
	UpdatedAt   time.Time
}

// TeamMemberCandidate is the minimal public user projection exposed to team managers during member search.
type TeamMemberCandidate struct {
	ID          uuid.UUID
	Username    string
	Email       string
	DisplayName string
}

// Website is a tracked web property owned either by a user or by a team.
type Website struct {
	ID              uuid.UUID
	Name            string
	Domain          string
	ShareID         string
	UserID          *uuid.UUID
	TeamID          *uuid.UUID
	CreatedBy       uuid.UUID
	RecorderEnabled bool         `json:"recorderEnabled"`
	ReplayConfig    ReplayConfig `json:"replayConfig"`
	ResetAt         *time.Time
	CreatedAt       time.Time
	UpdatedAt       time.Time
}

// AccessibleWebsite enriches Website with ownership workspace context, effective role, and pin state.
type AccessibleWebsite struct {
	Website       Website
	WorkspaceType string // "personal" or "team"
	TeamName      string
	EffectiveRole string // "owner", "admin", or TeamRole
	CanManage     bool
	Pinned        bool
}

// OIDCSettings represents the effective SSO configuration exposed to /admin/sso and /api/admin/sso.
// ClientSecret is never returned to callers; HasSecret indicates presence.
type OIDCSettings struct {
	Issuer        string   `json:"issuer"`
	ClientID      string   `json:"clientId"`
	HasSecret     bool     `json:"hasSecret"`
	Scopes        string   `json:"scopes"`
	EmailClaim    string   `json:"emailClaim"`
	NameClaim     string   `json:"nameClaim"`
	UsernameClaim string   `json:"usernameClaim"`
	GroupsClaim   string   `json:"groupsClaim"`
	AdminGroup    string   `json:"adminGroup"`
	UserGroup     string   `json:"userGroup"`
	ViewerGroup   string   `json:"viewerGroup"`
	TeamPrefix    string   `json:"teamPrefix"`
	RequireGroup  bool     `json:"requireGroup"`
	AutoProvision bool     `json:"autoProvision"`
	RedirectURL   string   `json:"redirectUrl"`
	FromEnv       []string `json:"fromEnv"`
}

// OIDCSettingsUpdate carries admin SSO updates from /admin/sso or /api/admin/sso.
type OIDCSettingsUpdate struct {
	Issuer        string
	ClientID      string
	ClientSecret  string // optional; blank preserves existing secret
	Scopes        string
	EmailClaim    string
	NameClaim     string
	UsernameClaim string
	GroupsClaim   string
	AdminGroup    string
	UserGroup     string
	ViewerGroup   string
	TeamPrefix    string
	RequireGroup  bool
	AutoProvision bool
}
