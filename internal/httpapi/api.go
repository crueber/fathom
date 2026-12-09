package httpapi

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/crueber/fathom/internal/config"
	"github.com/crueber/fathom/internal/domain"
	"github.com/crueber/fathom/internal/oidc"
	"github.com/crueber/fathom/internal/service"
	"github.com/google/uuid"
)

type authedHandler func(http.ResponseWriter, *http.Request, domain.Principal)

// RegisterAPI registers all Phase 1 JSON REST API endpoints on mux.
func RegisterAPI(mux *http.ServeMux, svc *service.Service, prov oidc.Provider, cfg config.Config) {
	auth := func(fn authedHandler) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			p, ok := AuthenticateRequest(r, svc)
			if !ok {
				WriteError(w, domain.ErrUnauthorized)
				return
			}
			if isMutatingMethod(r.Method) && !ValidateCSRF(r, p) {
				WriteError(w, domain.ErrForbidden)
				return
			}
			fn(w, r, p)
		}
	}

	noStoreAuth := func(fn authedHandler) http.HandlerFunc {
		h := auth(fn)
		return func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Cache-Control", "no-store")
			w.Header().Set("Vary", "Cookie")
			h(w, r)
		}
	}

	// Health & auth verification
	mux.HandleFunc("GET /api/heartbeat", func(w http.ResponseWriter, r *http.Request) {
		if err := svc.Ping(r.Context()); err != nil {
			WriteJSON(w, http.StatusServiceUnavailable, map[string]any{
				"ok":     false,
				"status": "unavailable",
			})
			return
		}
		WriteJSON(w, http.StatusOK, map[string]any{
			"ok":     true,
			"status": "ok",
		})
	})

	mux.HandleFunc("GET /api/auth/verify", noStoreAuth(func(w http.ResponseWriter, r *http.Request, p domain.Principal) {
		resp := struct {
			User       userDTO           `json:"user"`
			AuthMethod domain.AuthMethod `json:"authMethod"`
			CSRFToken  string            `json:"csrfToken,omitempty"`
		}{
			User:       toUserDTO(p.User),
			AuthMethod: p.AuthMethod,
			CSRFToken:  p.CSRFToken,
		}
		WriteJSON(w, http.StatusOK, resp)
	}))

	mux.HandleFunc("POST /api/auth/logout", auth(func(w http.ResponseWriter, r *http.Request, p domain.Principal) {
		if err := svc.Logout(r.Context(), p.SessionID); err != nil {
			WriteError(w, err)
			return
		}
		ClearSessionCookie(w, cfg)

		resp := struct {
			OK            bool   `json:"ok"`
			EndSessionURL string `json:"endSessionUrl,omitempty"`
		}{OK: true}
		if prov != nil {
			postLogout := "/login"
			if base := strings.TrimRight(strings.TrimSpace(cfg.BaseURL), "/"); base != "" {
				postLogout = base + "/login"
			}
			resp.EndSessionURL = prov.EndSessionURL(r.Context(), postLogout)
		}
		WriteJSON(w, http.StatusOK, resp)
	}))

	// Caller profile, API keys, and accessible websites
	mux.HandleFunc("GET /api/me", auth(func(w http.ResponseWriter, r *http.Request, p domain.Principal) {
		WriteJSON(w, http.StatusOK, toUserDTO(p.User))
	}))

	mux.HandleFunc("PATCH /api/me", auth(func(w http.ResponseWriter, r *http.Request, p domain.Principal) {
		var req struct {
			DisplayName *string `json:"displayName"`
			Locale      *string `json:"locale"`
			Theme       *string `json:"theme"`
		}
		if err := decodeJSON(r, &req); err != nil {
			WriteError(w, err)
			return
		}
		displayName := p.User.DisplayName
		if req.DisplayName != nil {
			displayName = *req.DisplayName
		}
		locale := p.User.Locale
		if req.Locale != nil {
			locale = *req.Locale
		}
		theme := p.User.Theme
		if req.Theme != nil {
			theme = *req.Theme
		}
		updated, err := svc.UpdateProfile(r.Context(), p, displayName, locale, theme)
		if err != nil {
			WriteError(w, err)
			return
		}
		WriteJSON(w, http.StatusOK, toUserDTO(updated))
	}))

	mux.HandleFunc("GET /api/me/api-keys", auth(func(w http.ResponseWriter, r *http.Request, p domain.Principal) {
		keys, err := svc.ListAPIKeys(r.Context(), p)
		if err != nil {
			WriteError(w, err)
			return
		}
		WriteJSON(w, http.StatusOK, mapSlice(keys, toAPIKeyDTO))
	}))

	mux.HandleFunc("POST /api/me/api-keys", noStoreAuth(func(w http.ResponseWriter, r *http.Request, p domain.Principal) {
		var req struct {
			Name      string     `json:"name"`
			ExpiresAt *time.Time `json:"expiresAt"`
		}
		if err := decodeJSON(r, &req); err != nil {
			WriteError(w, err)
			return
		}
		created, err := svc.CreateAPIKey(r.Context(), p, req.Name, req.ExpiresAt)
		if err != nil {
			WriteError(w, err)
			return
		}
		WriteJSON(w, http.StatusCreated, struct {
			APIKey apiKeyDTO `json:"apiKey"`
			RawKey string    `json:"rawKey"`
		}{
			APIKey: toAPIKeyDTO(created.APIKey),
			RawKey: created.RawKey,
		})
	}))

	mux.HandleFunc("DELETE /api/me/api-keys/{keyId}", auth(func(w http.ResponseWriter, r *http.Request, p domain.Principal) {
		keyID, err := parsePathUUID(r, "keyId")
		if err != nil {
			WriteError(w, err)
			return
		}
		if err := svc.DeleteAPIKey(r.Context(), p, keyID); err != nil {
			WriteError(w, err)
			return
		}
		WriteJSON(w, http.StatusOK, map[string]bool{"ok": true})
	}))

	mux.HandleFunc("GET /api/me/websites", auth(func(w http.ResponseWriter, r *http.Request, p domain.Principal) {
		websites, err := svc.ListAccessibleWebsites(r.Context(), p)
		if err != nil {
			WriteError(w, err)
			return
		}
		WriteJSON(w, http.StatusOK, mapSlice(websites, toAccessibleWebsiteDTO))
	}))

	// Users
	mux.HandleFunc("GET /api/users", auth(func(w http.ResponseWriter, r *http.Request, p domain.Principal) {
		users, err := svc.ListUsers(r.Context(), p)
		if err != nil {
			WriteError(w, err)
			return
		}
		WriteJSON(w, http.StatusOK, mapSlice(users, toUserDTO))
	}))

	mux.HandleFunc("GET /api/users/{userId}", auth(func(w http.ResponseWriter, r *http.Request, p domain.Principal) {
		userID, err := parsePathUUID(r, "userId")
		if err != nil {
			WriteError(w, err)
			return
		}
		user, err := svc.GetUser(r.Context(), p, userID)
		if err != nil {
			WriteError(w, err)
			return
		}
		WriteJSON(w, http.StatusOK, toUserDTO(user))
	}))

	mux.HandleFunc("DELETE /api/users/{userId}", auth(func(w http.ResponseWriter, r *http.Request, p domain.Principal) {
		userID, err := parsePathUUID(r, "userId")
		if err != nil {
			WriteError(w, err)
			return
		}
		if err := svc.DeleteUser(r.Context(), p, userID); err != nil {
			WriteError(w, err)
			return
		}
		WriteJSON(w, http.StatusOK, map[string]bool{"ok": true})
	}))

	mux.HandleFunc("GET /api/users/{userId}/teams", auth(func(w http.ResponseWriter, r *http.Request, p domain.Principal) {
		userID, err := parsePathUUID(r, "userId")
		if err != nil {
			WriteError(w, err)
			return
		}
		teams, err := svc.ListUserTeams(r.Context(), p, userID)
		if err != nil {
			WriteError(w, err)
			return
		}
		WriteJSON(w, http.StatusOK, mapSlice(teams, func(t domain.TeamWithRole) teamWithRoleDTO {
			return toTeamWithRoleDTOForPrincipal(p, t)
		}))
	}))

	mux.HandleFunc("GET /api/users/{userId}/websites", auth(func(w http.ResponseWriter, r *http.Request, p domain.Principal) {
		userID, err := parsePathUUID(r, "userId")
		if err != nil {
			WriteError(w, err)
			return
		}
		websites, err := svc.ListUserWebsites(r.Context(), p, userID)
		if err != nil {
			WriteError(w, err)
			return
		}
		WriteJSON(w, http.StatusOK, mapSlice(websites, toAccessibleWebsiteDTO))
	}))

	// Teams
	mux.HandleFunc("GET /api/teams", auth(func(w http.ResponseWriter, r *http.Request, p domain.Principal) {
		teams, err := svc.ListMyTeams(r.Context(), p)
		if err != nil {
			WriteError(w, err)
			return
		}
		WriteJSON(w, http.StatusOK, mapSlice(teams, func(t domain.TeamWithRole) teamWithRoleDTO {
			return toTeamWithRoleDTOForPrincipal(p, t)
		}))
	}))

	mux.HandleFunc("POST /api/teams", auth(func(w http.ResponseWriter, r *http.Request, p domain.Principal) {
		var req struct {
			Name string `json:"name"`
		}
		if err := decodeJSON(r, &req); err != nil {
			WriteError(w, err)
			return
		}
		team, err := svc.CreateTeam(r.Context(), p, req.Name)
		if err != nil {
			WriteError(w, err)
			return
		}
		WriteJSON(w, http.StatusCreated, toTeamDTO(team))
	}))

	mux.HandleFunc("POST /api/teams/join", auth(func(w http.ResponseWriter, r *http.Request, p domain.Principal) {
		var req struct {
			AccessCode string `json:"accessCode"`
		}
		if err := decodeJSON(r, &req); err != nil {
			WriteError(w, err)
			return
		}
		team, err := svc.JoinTeamByAccessCode(r.Context(), p, req.AccessCode)
		if err != nil {
			WriteError(w, err)
			return
		}
		WriteJSON(w, http.StatusOK, toTeamDTO(team))
	}))

	mux.HandleFunc("GET /api/teams/{teamId}", auth(func(w http.ResponseWriter, r *http.Request, p domain.Principal) {
		teamID, err := parsePathUUID(r, "teamId")
		if err != nil {
			WriteError(w, err)
			return
		}
		team, err := svc.GetTeam(r.Context(), p, teamID)
		if err != nil {
			WriteError(w, err)
			return
		}
		WriteJSON(w, http.StatusOK, toTeamWithRoleDTOForPrincipal(p, team))
	}))

	mux.HandleFunc("PATCH /api/teams/{teamId}", auth(func(w http.ResponseWriter, r *http.Request, p domain.Principal) {
		teamID, err := parsePathUUID(r, "teamId")
		if err != nil {
			WriteError(w, err)
			return
		}
		var req struct {
			Name                 *string `json:"name"`
			RegenerateAccessCode bool    `json:"regenerateAccessCode"`
		}
		if err := decodeJSON(r, &req); err != nil {
			WriteError(w, err)
			return
		}
		var name string
		if req.Name != nil {
			name = *req.Name
		} else {
			cur, err := svc.GetTeam(r.Context(), p, teamID)
			if err != nil {
				WriteError(w, err)
				return
			}
			name = cur.Team.Name
		}
		team, err := svc.UpdateTeam(r.Context(), p, teamID, name, req.RegenerateAccessCode)
		if err != nil {
			WriteError(w, err)
			return
		}
		WriteJSON(w, http.StatusOK, toTeamDTO(team))
	}))

	mux.HandleFunc("DELETE /api/teams/{teamId}", auth(func(w http.ResponseWriter, r *http.Request, p domain.Principal) {
		teamID, err := parsePathUUID(r, "teamId")
		if err != nil {
			WriteError(w, err)
			return
		}
		if err := svc.DeleteTeam(r.Context(), p, teamID); err != nil {
			WriteError(w, err)
			return
		}
		WriteJSON(w, http.StatusOK, map[string]bool{"ok": true})
	}))

	mux.HandleFunc("GET /api/teams/{teamId}/users", auth(func(w http.ResponseWriter, r *http.Request, p domain.Principal) {
		teamID, err := parsePathUUID(r, "teamId")
		if err != nil {
			WriteError(w, err)
			return
		}
		members, err := svc.ListTeamMembers(r.Context(), p, teamID)
		if err != nil {
			WriteError(w, err)
			return
		}
		WriteJSON(w, http.StatusOK, mapSlice(members, toTeamMemberDTO))
	}))

	mux.HandleFunc("POST /api/teams/{teamId}/users", auth(func(w http.ResponseWriter, r *http.Request, p domain.Principal) {
		teamID, err := parsePathUUID(r, "teamId")
		if err != nil {
			WriteError(w, err)
			return
		}
		var req struct {
			UserID uuid.UUID       `json:"userId"`
			Role   domain.TeamRole `json:"role"`
		}
		if err := decodeJSON(r, &req); err != nil {
			WriteError(w, err)
			return
		}
		member, err := svc.AddTeamMember(r.Context(), p, teamID, req.UserID, req.Role)
		if err != nil {
			WriteError(w, err)
			return
		}
		WriteJSON(w, http.StatusCreated, toTeamMemberDTO(member))
	}))

	mux.HandleFunc("PATCH /api/teams/{teamId}/users/{userId}", auth(func(w http.ResponseWriter, r *http.Request, p domain.Principal) {
		teamID, err := parsePathUUID(r, "teamId")
		if err != nil {
			WriteError(w, err)
			return
		}
		userID, err := parsePathUUID(r, "userId")
		if err != nil {
			WriteError(w, err)
			return
		}
		var req struct {
			Role domain.TeamRole `json:"role"`
		}
		if err := decodeJSON(r, &req); err != nil {
			WriteError(w, err)
			return
		}
		member, err := svc.UpdateTeamMemberRole(r.Context(), p, teamID, userID, req.Role)
		if err != nil {
			WriteError(w, err)
			return
		}
		WriteJSON(w, http.StatusOK, toTeamMemberDTO(member))
	}))

	mux.HandleFunc("DELETE /api/teams/{teamId}/users/{userId}", auth(func(w http.ResponseWriter, r *http.Request, p domain.Principal) {
		teamID, err := parsePathUUID(r, "teamId")
		if err != nil {
			WriteError(w, err)
			return
		}
		userID, err := parsePathUUID(r, "userId")
		if err != nil {
			WriteError(w, err)
			return
		}
		if err := svc.RemoveTeamMember(r.Context(), p, teamID, userID); err != nil {
			WriteError(w, err)
			return
		}
		WriteJSON(w, http.StatusOK, map[string]bool{"ok": true})
	}))

	mux.HandleFunc("GET /api/teams/{teamId}/websites", auth(func(w http.ResponseWriter, r *http.Request, p domain.Principal) {
		teamID, err := parsePathUUID(r, "teamId")
		if err != nil {
			WriteError(w, err)
			return
		}
		websites, err := svc.ListTeamWebsites(r.Context(), p, teamID)
		if err != nil {
			WriteError(w, err)
			return
		}
		WriteJSON(w, http.StatusOK, mapSlice(websites, toWebsiteDTO))
	}))

	// Websites
	mux.HandleFunc("GET /api/websites", auth(func(w http.ResponseWriter, r *http.Request, p domain.Principal) {
		websites, err := svc.ListAccessibleWebsites(r.Context(), p)
		if err != nil {
			WriteError(w, err)
			return
		}
		WriteJSON(w, http.StatusOK, mapSlice(websites, toAccessibleWebsiteDTO))
	}))

	mux.HandleFunc("POST /api/websites", auth(func(w http.ResponseWriter, r *http.Request, p domain.Principal) {
		var req struct {
			Name   string     `json:"name"`
			Domain string     `json:"domain"`
			TeamID *uuid.UUID `json:"teamId"`
		}
		if err := decodeJSON(r, &req); err != nil {
			WriteError(w, err)
			return
		}
		site, err := svc.CreateWebsite(r.Context(), p, req.Name, req.Domain, req.TeamID)
		if err != nil {
			WriteError(w, err)
			return
		}
		WriteJSON(w, http.StatusCreated, toWebsiteDTO(site))
	}))

	mux.HandleFunc("GET /api/websites/{websiteId}", auth(func(w http.ResponseWriter, r *http.Request, p domain.Principal) {
		websiteID, err := parsePathUUID(r, "websiteId")
		if err != nil {
			WriteError(w, err)
			return
		}
		site, err := svc.GetWebsite(r.Context(), p, websiteID)
		if err != nil {
			WriteError(w, err)
			return
		}
		WriteJSON(w, http.StatusOK, toAccessibleWebsiteDTO(site))
	}))

	mux.HandleFunc("PATCH /api/websites/{websiteId}", auth(func(w http.ResponseWriter, r *http.Request, p domain.Principal) {
		websiteID, err := parsePathUUID(r, "websiteId")
		if err != nil {
			WriteError(w, err)
			return
		}
		var req struct {
			Name   *string `json:"name"`
			Domain *string `json:"domain"`
		}
		if err := decodeJSON(r, &req); err != nil {
			WriteError(w, err)
			return
		}
		var name, domainName string
		if req.Name == nil || req.Domain == nil {
			cur, err := svc.GetWebsite(r.Context(), p, websiteID)
			if err != nil {
				WriteError(w, err)
				return
			}
			name = cur.Website.Name
			domainName = cur.Website.Domain
		}
		if req.Name != nil {
			name = *req.Name
		}
		if req.Domain != nil {
			domainName = *req.Domain
		}
		site, err := svc.UpdateWebsite(r.Context(), p, websiteID, name, domainName)
		if err != nil {
			WriteError(w, err)
			return
		}
		WriteJSON(w, http.StatusOK, toWebsiteDTO(site))
	}))

	mux.HandleFunc("DELETE /api/websites/{websiteId}", auth(func(w http.ResponseWriter, r *http.Request, p domain.Principal) {
		websiteID, err := parsePathUUID(r, "websiteId")
		if err != nil {
			WriteError(w, err)
			return
		}
		if err := svc.DeleteWebsite(r.Context(), p, websiteID); err != nil {
			WriteError(w, err)
			return
		}
		WriteJSON(w, http.StatusOK, map[string]bool{"ok": true})
	}))

	mux.HandleFunc("POST /api/websites/{websiteId}/reset", auth(func(w http.ResponseWriter, r *http.Request, p domain.Principal) {
		websiteID, err := parsePathUUID(r, "websiteId")
		if err != nil {
			WriteError(w, err)
			return
		}
		if err := svc.ResetWebsite(r.Context(), p, websiteID); err != nil {
			WriteError(w, err)
			return
		}
		WriteJSON(w, http.StatusOK, map[string]bool{"ok": true})
	}))

	mux.HandleFunc("POST /api/websites/{websiteId}/transfer", auth(func(w http.ResponseWriter, r *http.Request, p domain.Principal) {
		websiteID, err := parsePathUUID(r, "websiteId")
		if err != nil {
			WriteError(w, err)
			return
		}
		var req struct {
			UserID *uuid.UUID `json:"userId"`
			TeamID *uuid.UUID `json:"teamId"`
		}
		if err := decodeJSON(r, &req); err != nil {
			WriteError(w, err)
			return
		}
		site, err := svc.TransferWebsite(r.Context(), p, websiteID, req.UserID, req.TeamID)
		if err != nil {
			WriteError(w, err)
			return
		}
		WriteJSON(w, http.StatusOK, toWebsiteDTO(site))
	}))

	mux.HandleFunc("POST /api/websites/{websiteId}/pin", auth(func(w http.ResponseWriter, r *http.Request, p domain.Principal) {
		websiteID, err := parsePathUUID(r, "websiteId")
		if err != nil {
			WriteError(w, err)
			return
		}
		if err := svc.SetWebsitePinned(r.Context(), p, websiteID, true); err != nil {
			WriteError(w, err)
			return
		}
		WriteJSON(w, http.StatusOK, map[string]bool{"ok": true, "pinned": true})
	}))

	mux.HandleFunc("DELETE /api/websites/{websiteId}/pin", auth(func(w http.ResponseWriter, r *http.Request, p domain.Principal) {
		websiteID, err := parsePathUUID(r, "websiteId")
		if err != nil {
			WriteError(w, err)
			return
		}
		if err := svc.SetWebsitePinned(r.Context(), p, websiteID, false); err != nil {
			WriteError(w, err)
			return
		}
		WriteJSON(w, http.StatusOK, map[string]bool{"ok": true, "pinned": false})
	}))

	// Admin endpoints (browser admin sessions only)
	mux.HandleFunc("GET /api/admin/users", auth(func(w http.ResponseWriter, r *http.Request, p domain.Principal) {
		users, err := svc.ListUsers(r.Context(), p)
		if err != nil {
			WriteError(w, err)
			return
		}
		WriteJSON(w, http.StatusOK, mapSlice(users, toUserDTO))
	}))

	mux.HandleFunc("PATCH /api/admin/users/{userId}", auth(func(w http.ResponseWriter, r *http.Request, p domain.Principal) {
		userID, err := parsePathUUID(r, "userId")
		if err != nil {
			WriteError(w, err)
			return
		}
		var req struct {
			IsActive *bool `json:"isActive"`
		}
		if err := decodeJSON(r, &req); err != nil {
			WriteError(w, err)
			return
		}
		if req.IsActive == nil {
			WriteError(w, fmt.Errorf("%w: isActive is required", domain.ErrValidation))
			return
		}
		user, err := svc.SetUserActive(r.Context(), p, userID, *req.IsActive)
		if err != nil {
			WriteError(w, err)
			return
		}
		WriteJSON(w, http.StatusOK, toUserDTO(user))
	}))

	mux.HandleFunc("GET /api/admin/teams", auth(func(w http.ResponseWriter, r *http.Request, p domain.Principal) {
		teams, err := svc.ListAllTeamsAdmin(r.Context(), p)
		if err != nil {
			WriteError(w, err)
			return
		}
		WriteJSON(w, http.StatusOK, mapSlice(teams, toTeamWithRoleDTO))
	}))

	mux.HandleFunc("GET /api/admin/websites", auth(func(w http.ResponseWriter, r *http.Request, p domain.Principal) {
		websites, err := svc.ListAllWebsitesAdmin(r.Context(), p)
		if err != nil {
			WriteError(w, err)
			return
		}
		WriteJSON(w, http.StatusOK, mapSlice(websites, toWebsiteDTO))
	}))

	mux.HandleFunc("GET /api/admin/sso", auth(func(w http.ResponseWriter, r *http.Request, p domain.Principal) {
		settings, err := svc.GetOIDCSettings(r.Context(), p)
		if err != nil {
			WriteError(w, err)
			return
		}
		WriteJSON(w, http.StatusOK, settings)
	}))

	mux.HandleFunc("PUT /api/admin/sso", auth(func(w http.ResponseWriter, r *http.Request, p domain.Principal) {
		var req struct {
			Issuer        *string `json:"issuer"`
			ClientID      *string `json:"clientId"`
			ClientSecret  string  `json:"clientSecret"`
			Scopes        *string `json:"scopes"`
			EmailClaim    *string `json:"emailClaim"`
			NameClaim     *string `json:"nameClaim"`
			UsernameClaim *string `json:"usernameClaim"`
			GroupsClaim   *string `json:"groupsClaim"`
			AdminGroup    *string `json:"adminGroup"`
			UserGroup     *string `json:"userGroup"`
			ViewerGroup   *string `json:"viewerGroup"`
			TeamPrefix    *string `json:"teamPrefix"`
			RequireGroup  *bool   `json:"requireGroup"`
			AutoProvision *bool   `json:"autoProvision"`
		}
		if err := decodeJSON(r, &req); err != nil {
			WriteError(w, err)
			return
		}
		cur, err := svc.GetOIDCSettings(r.Context(), p)
		if err != nil {
			WriteError(w, err)
			return
		}
		upd := domain.OIDCSettingsUpdate{
			Issuer:        pickOptString(req.Issuer, cur.Issuer),
			ClientID:      pickOptString(req.ClientID, cur.ClientID),
			ClientSecret:  req.ClientSecret,
			Scopes:        pickOptString(req.Scopes, cur.Scopes),
			EmailClaim:    pickOptString(req.EmailClaim, cur.EmailClaim),
			NameClaim:     pickOptString(req.NameClaim, cur.NameClaim),
			UsernameClaim: pickOptString(req.UsernameClaim, cur.UsernameClaim),
			GroupsClaim:   pickOptString(req.GroupsClaim, cur.GroupsClaim),
			AdminGroup:    pickOptString(req.AdminGroup, cur.AdminGroup),
			UserGroup:     pickOptString(req.UserGroup, cur.UserGroup),
			ViewerGroup:   pickOptString(req.ViewerGroup, cur.ViewerGroup),
			TeamPrefix:    pickOptString(req.TeamPrefix, cur.TeamPrefix),
			RequireGroup:  pickOptBool(req.RequireGroup, cur.RequireGroup),
			AutoProvision: pickOptBool(req.AutoProvision, cur.AutoProvision),
		}
		updated, err := svc.UpdateOIDCSettings(r.Context(), p, upd)
		if err != nil {
			WriteError(w, err)
			return
		}
		WriteJSON(w, http.StatusOK, updated)
	}))

	registerAnalyticsRoutes(mux, auth, svc)
	registerEventSessionRoutes(mux, auth, svc)
	registerReportRoutes(mux, auth, svc)
	registerPhase6Routes(mux, auth, svc, cfg)
	registerPhase7Routes(mux, auth, svc)
}

type userDTO struct {
	ID          uuid.UUID         `json:"id"`
	Username    string            `json:"username"`
	Email       string            `json:"email"`
	DisplayName string            `json:"displayName"`
	Role        domain.GlobalRole `json:"role"`
	OIDCGroups  []string          `json:"oidcGroups"`
	Locale      string            `json:"locale"`
	Theme       string            `json:"theme"`
	IsActive    bool              `json:"isActive"`
	LastLoginAt *time.Time        `json:"lastLoginAt,omitempty"`
	CreatedAt   time.Time         `json:"createdAt"`
	UpdatedAt   time.Time         `json:"updatedAt"`
}

type apiKeyDTO struct {
	ID         uuid.UUID  `json:"id"`
	Name       string     `json:"name"`
	KeyPrefix  string     `json:"keyPrefix"`
	LastUsedAt *time.Time `json:"lastUsedAt,omitempty"`
	ExpiresAt  *time.Time `json:"expiresAt,omitempty"`
	CreatedAt  time.Time  `json:"createdAt"`
}

type teamDTO struct {
	ID         uuid.UUID `json:"id"`
	Name       string    `json:"name"`
	AccessCode string    `json:"accessCode,omitempty"`
	OIDCGroup  string    `json:"oidcGroup,omitempty"`
	CreatedAt  time.Time `json:"createdAt"`
	UpdatedAt  time.Time `json:"updatedAt"`
}

type teamWithRoleDTO struct {
	Team         teamDTO         `json:"team"`
	Role         domain.TeamRole `json:"role"`
	Source       string          `json:"source"`
	MemberCount  int             `json:"memberCount"`
	WebsiteCount int             `json:"websiteCount"`
}

type teamMemberDTO struct {
	ID          uuid.UUID       `json:"id"`
	TeamID      uuid.UUID       `json:"teamId"`
	UserID      uuid.UUID       `json:"userId"`
	Username    string          `json:"username"`
	Email       string          `json:"email"`
	DisplayName string          `json:"displayName"`
	Role        domain.TeamRole `json:"role"`
	Source      string          `json:"source"`
	CreatedAt   time.Time       `json:"createdAt"`
	UpdatedAt   time.Time       `json:"updatedAt"`
}

type websiteDTO struct {
	ID        uuid.UUID  `json:"id"`
	Name      string     `json:"name"`
	Domain    string     `json:"domain"`
	ShareID   string     `json:"shareId,omitempty"`
	UserID    *uuid.UUID `json:"userId,omitempty"`
	TeamID    *uuid.UUID `json:"teamId,omitempty"`
	CreatedBy uuid.UUID  `json:"createdBy"`
	ResetAt   *time.Time `json:"resetAt,omitempty"`
	CreatedAt time.Time  `json:"createdAt"`
	UpdatedAt time.Time  `json:"updatedAt"`
}

type accessibleWebsiteDTO struct {
	Website       websiteDTO `json:"website"`
	WorkspaceType string     `json:"workspaceType"`
	TeamName      string     `json:"teamName,omitempty"`
	EffectiveRole string     `json:"effectiveRole"`
	CanManage     bool       `json:"canManage"`
	Pinned        bool       `json:"pinned"`
}

func toUserDTO(u domain.User) userDTO {
	groups := u.OIDCGroups
	if groups == nil {
		groups = []string{}
	}
	return userDTO{
		ID:          u.ID,
		Username:    u.Username,
		Email:       u.Email,
		DisplayName: u.DisplayName,
		Role:        u.Role,
		OIDCGroups:  groups,
		Locale:      u.Locale,
		Theme:       u.Theme,
		IsActive:    u.IsActive,
		LastLoginAt: u.LastLoginAt,
		CreatedAt:   u.CreatedAt,
		UpdatedAt:   u.UpdatedAt,
	}
}

func toAPIKeyDTO(k domain.APIKey) apiKeyDTO {
	return apiKeyDTO{
		ID:         k.ID,
		Name:       k.Name,
		KeyPrefix:  k.KeyPrefix,
		LastUsedAt: k.LastUsedAt,
		ExpiresAt:  k.ExpiresAt,
		CreatedAt:  k.CreatedAt,
	}
}

func toTeamDTO(t domain.Team) teamDTO {
	return teamDTO{
		ID:         t.ID,
		Name:       t.Name,
		AccessCode: t.AccessCode,
		OIDCGroup:  t.OIDCGroup,
		CreatedAt:  t.CreatedAt,
		UpdatedAt:  t.UpdatedAt,
	}
}

func canManageTeam(p domain.Principal, role domain.TeamRole) bool {
	if p.User.Role == domain.RoleViewOnly {
		return false
	}
	return p.User.Role == domain.RoleAdmin || role == domain.TeamRoleOwner || role == domain.TeamRoleManager
}

func toTeamWithRoleDTO(t domain.TeamWithRole) teamWithRoleDTO {
	return teamWithRoleDTO{
		Team:         toTeamDTO(t.Team),
		Role:         t.Role,
		Source:       t.Source,
		MemberCount:  t.MemberCount,
		WebsiteCount: t.WebsiteCount,
	}
}

func toTeamWithRoleDTOForPrincipal(p domain.Principal, t domain.TeamWithRole) teamWithRoleDTO {
	dto := toTeamWithRoleDTO(t)
	if !canManageTeam(p, t.Role) {
		dto.Team.AccessCode = ""
	}
	return dto
}

func toTeamMemberDTO(m domain.TeamMember) teamMemberDTO {
	return teamMemberDTO{
		ID:          m.ID,
		TeamID:      m.TeamID,
		UserID:      m.UserID,
		Username:    m.Username,
		Email:       m.Email,
		DisplayName: m.DisplayName,
		Role:        m.Role,
		Source:      m.Source,
		CreatedAt:   m.CreatedAt,
		UpdatedAt:   m.UpdatedAt,
	}
}

func toWebsiteDTO(w domain.Website) websiteDTO {
	return websiteDTO{
		ID:        w.ID,
		Name:      w.Name,
		Domain:    w.Domain,
		ShareID:   w.ShareID,
		UserID:    w.UserID,
		TeamID:    w.TeamID,
		CreatedBy: w.CreatedBy,
		ResetAt:   w.ResetAt,
		CreatedAt: w.CreatedAt,
		UpdatedAt: w.UpdatedAt,
	}
}

func toAccessibleWebsiteDTO(w domain.AccessibleWebsite) accessibleWebsiteDTO {
	return accessibleWebsiteDTO{
		Website:       toWebsiteDTO(w.Website),
		WorkspaceType: w.WorkspaceType,
		TeamName:      w.TeamName,
		EffectiveRole: w.EffectiveRole,
		CanManage:     w.CanManage,
		Pinned:        w.Pinned,
	}
}

func mapSlice[In, Out any](in []In, fn func(In) Out) []Out {
	out := make([]Out, len(in))
	for i, item := range in {
		out[i] = fn(item)
	}
	return out
}

func parsePathUUID(r *http.Request, name string) (uuid.UUID, error) {
	id, err := uuid.Parse(strings.TrimSpace(r.PathValue(name)))
	if err != nil {
		return uuid.Nil, fmt.Errorf("%w: invalid %s", domain.ErrValidation, name)
	}
	return id, nil
}

func decodeJSON(r *http.Request, dst any) error {
	if r.Body == nil {
		return fmt.Errorf("%w: request body is required", domain.ErrValidation)
	}
	dec := json.NewDecoder(http.MaxBytesReader(nil, r.Body, 1<<20))
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		return fmt.Errorf("%w: invalid JSON body", domain.ErrValidation)
	}
	var trailing any
	if err := dec.Decode(&trailing); err != io.EOF {
		return fmt.Errorf("%w: unexpected trailing JSON data", domain.ErrValidation)
	}
	return nil
}

func pickOptString(v *string, fallback string) string {
	if v != nil {
		return *v
	}
	return fallback
}

func pickOptBool(v *bool, fallback bool) bool {
	if v != nil {
		return *v
	}
	return fallback
}
