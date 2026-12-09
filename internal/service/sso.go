package service

import (
	"context"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/crueber/fathom/internal/crypto"
	"github.com/crueber/fathom/internal/domain"
	"github.com/crueber/fathom/internal/oidc"
)

const (
	ssoSettingPrefix      = "sso."
	ssoKeyIssuer          = "sso.issuer"
	ssoKeyClientID        = "sso.client_id"
	ssoKeyClientSecretEnc = "sso.client_secret_enc"
	ssoKeyScopes          = "sso.scopes"
	ssoKeyEmailClaim      = "sso.email_claim"
	ssoKeyNameClaim       = "sso.name_claim"
	ssoKeyUsernameClaim   = "sso.username_claim"
	ssoKeyGroupsClaim     = "sso.groups_claim"
	ssoKeyAdminGroup      = "sso.admin_group"
	ssoKeyUserGroup       = "sso.user_group"
	ssoKeyViewerGroup     = "sso.viewer_group"
	ssoKeyTeamPrefix      = "sso.team_prefix"
	ssoKeyRequireGroup    = "sso.require_group"
	ssoKeyAutoProvision   = "sso.auto_provision"
)

// GetOIDCSettings returns the effective OIDC configuration for admins without exposing raw secrets.
func (s *Service) GetOIDCSettings(ctx context.Context, p domain.Principal) (domain.OIDCSettings, error) {
	if err := requireAdmin(p); err != nil {
		return domain.OIDCSettings{}, err
	}
	settings, _, err := s.GetEffectiveOIDCSettings(ctx)
	return settings, err
}

// GetEffectiveOIDCSettings resolves effective OIDC settings (env overrides DB overrides defaults)
// along with the decrypted client secret for internal relying-party configuration.
func (s *Service) GetEffectiveOIDCSettings(ctx context.Context) (domain.OIDCSettings, string, error) {
	dbMap, err := s.store.GetAppSettingsByPrefix(ctx, ssoSettingPrefix)
	if err != nil {
		return domain.OIDCSettings{}, "", err
	}

	pickStr := func(envField, dbKey, cfgVal string) string {
		if s.cfg.OIDC.FromEnv[envField] {
			return cfgVal
		}
		if v, ok := dbMap[dbKey]; ok {
			return v
		}
		return cfgVal
	}

	pickBool := func(envField, dbKey string, cfgVal bool) bool {
		if s.cfg.OIDC.FromEnv[envField] {
			return cfgVal
		}
		if v, ok := dbMap[dbKey]; ok {
			if b, err := strconv.ParseBool(strings.TrimSpace(v)); err == nil {
				return b
			}
		}
		return cfgVal
	}

	var clientSecret string
	if s.cfg.OIDC.FromEnv["clientSecret"] {
		clientSecret = s.cfg.OIDC.ClientSecret
	} else if enc, ok := dbMap[ssoKeyClientSecretEnc]; ok && enc != "" {
		if s.cfg.AppSecret == "" {
			return domain.OIDCSettings{}, "", fmt.Errorf("%w: FATHOM_APP_SECRET is required to decrypt stored OIDC client secret", domain.ErrValidation)
		}
		dec, err := crypto.DecryptWithRotation(enc, s.cfg.AppSecret, s.cfg.AppSecretPrevious)
		if err != nil {
			return domain.OIDCSettings{}, "", fmt.Errorf("decrypt OIDC client secret: %w", err)
		}
		clientSecret = dec
	} else {
		clientSecret = s.cfg.OIDC.ClientSecret
	}

	fromEnv := make([]string, 0, len(s.cfg.OIDC.FromEnv))
	for field, locked := range s.cfg.OIDC.FromEnv {
		if locked {
			fromEnv = append(fromEnv, field)
		}
	}
	slices.Sort(fromEnv)

	issuer := strings.TrimRight(strings.TrimSpace(pickStr("issuer", ssoKeyIssuer, s.cfg.OIDC.Issuer)), "/")
	redirectURL := strings.TrimRight(s.cfg.BaseURL, "/") + "/auth/oidc/callback"

	settings := domain.OIDCSettings{
		Issuer:        issuer,
		ClientID:      strings.TrimSpace(pickStr("clientId", ssoKeyClientID, s.cfg.OIDC.ClientID)),
		HasSecret:     clientSecret != "",
		Scopes:        strings.TrimSpace(pickStr("scopes", ssoKeyScopes, s.cfg.OIDC.Scopes)),
		EmailClaim:    strings.TrimSpace(pickStr("emailClaim", ssoKeyEmailClaim, s.cfg.OIDC.EmailClaim)),
		NameClaim:     strings.TrimSpace(pickStr("nameClaim", ssoKeyNameClaim, s.cfg.OIDC.NameClaim)),
		UsernameClaim: strings.TrimSpace(pickStr("usernameClaim", ssoKeyUsernameClaim, s.cfg.OIDC.UsernameClaim)),
		GroupsClaim:   strings.TrimSpace(pickStr("groupsClaim", ssoKeyGroupsClaim, s.cfg.OIDC.GroupsClaim)),
		AdminGroup:    strings.TrimSpace(pickStr("adminGroup", ssoKeyAdminGroup, s.cfg.OIDC.AdminGroup)),
		UserGroup:     strings.TrimSpace(pickStr("userGroup", ssoKeyUserGroup, s.cfg.OIDC.UserGroup)),
		ViewerGroup:   strings.TrimSpace(pickStr("viewerGroup", ssoKeyViewerGroup, s.cfg.OIDC.ViewerGroup)),
		TeamPrefix:    strings.TrimSpace(pickStr("teamPrefix", ssoKeyTeamPrefix, s.cfg.OIDC.TeamPrefix)),
		RequireGroup:  pickBool("requireGroup", ssoKeyRequireGroup, s.cfg.OIDC.RequireGroup),
		AutoProvision: pickBool("autoProvision", ssoKeyAutoProvision, s.cfg.OIDC.AutoProvision),
		RedirectURL:   redirectURL,
		FromEnv:       fromEnv,
	}

	return settings, clientSecret, nil
}

// ResolveOIDCClientConfig returns an oidc.ClientConfig ready for oidc.NewCoreOSProvider.
func (s *Service) ResolveOIDCClientConfig(ctx context.Context) (oidc.ClientConfig, error) {
	settings, secret, err := s.GetEffectiveOIDCSettings(ctx)
	if err != nil {
		return oidc.ClientConfig{}, err
	}
	scopes := strings.Fields(strings.ReplaceAll(settings.Scopes, ",", " "))
	return oidc.ClientConfig{
		Issuer:          settings.Issuer,
		ClientID:        settings.ClientID,
		ClientSecret:    secret,
		RedirectURL:     settings.RedirectURL,
		Scopes:          scopes,
		EmailClaim:      settings.EmailClaim,
		NameClaim:       settings.NameClaim,
		UsernameClaim:   settings.UsernameClaim,
		GroupsClaim:     settings.GroupsClaim,
		BlockPrivateIPs: s.cfg.OIDCBlockPrivateIPs,
	}, nil
}

func validateSSOField(name, val string, maxLen int) (string, error) {
	trimmed := strings.TrimSpace(val)
	if strings.ContainsAny(trimmed, "\r\n\x00") {
		return "", fmt.Errorf("%w: %s contains invalid control characters", domain.ErrValidation, name)
	}
	if len(trimmed) > maxLen {
		return "", fmt.Errorf("%w: %s exceeds maximum length of %d", domain.ErrValidation, name, maxLen)
	}
	return trimmed, nil
}

// UpdateOIDCSettings validates all admin SSO overrides before atomically persisting them
// in app_setting, skipping any fields locked by FATHOM_OIDC_* environment variables.
func (s *Service) UpdateOIDCSettings(ctx context.Context, p domain.Principal, upd domain.OIDCSettingsUpdate) (domain.OIDCSettings, error) {
	if err := requireAdmin(p); err != nil {
		return domain.OIDCSettings{}, err
	}

	issuer := strings.TrimRight(strings.TrimSpace(upd.Issuer), "/")
	if !s.cfg.OIDC.FromEnv["issuer"] && issuer != "" {
		if len(issuer) > 1024 {
			return domain.OIDCSettings{}, fmt.Errorf("%w: OIDC issuer URL too long", domain.ErrValidation)
		}
		validIssuer, err := oidc.ValidateIssuerURL(issuer, s.cfg.OIDCBlockPrivateIPs)
		if err != nil {
			return domain.OIDCSettings{}, fmt.Errorf("%w: %v", domain.ErrValidation, err)
		}
		issuer = validIssuer
	}

	clientID, err := validateSSOField("clientId", upd.ClientID, 512)
	if err != nil {
		return domain.OIDCSettings{}, err
	}
	scopes, err := validateSSOField("scopes", upd.Scopes, 512)
	if err != nil {
		return domain.OIDCSettings{}, err
	}
	emailClaim, err := validateSSOField("emailClaim", upd.EmailClaim, 256)
	if err != nil {
		return domain.OIDCSettings{}, err
	}
	nameClaim, err := validateSSOField("nameClaim", upd.NameClaim, 256)
	if err != nil {
		return domain.OIDCSettings{}, err
	}
	usernameClaim, err := validateSSOField("usernameClaim", upd.UsernameClaim, 256)
	if err != nil {
		return domain.OIDCSettings{}, err
	}
	groupsClaim, err := validateSSOField("groupsClaim", upd.GroupsClaim, 256)
	if err != nil {
		return domain.OIDCSettings{}, err
	}
	adminGroup, err := validateSSOField("adminGroup", upd.AdminGroup, 256)
	if err != nil {
		return domain.OIDCSettings{}, err
	}
	userGroup, err := validateSSOField("userGroup", upd.UserGroup, 256)
	if err != nil {
		return domain.OIDCSettings{}, err
	}
	viewerGroup, err := validateSSOField("viewerGroup", upd.ViewerGroup, 256)
	if err != nil {
		return domain.OIDCSettings{}, err
	}
	teamPrefix, err := validateSSOField("teamPrefix", upd.TeamPrefix, 256)
	if err != nil {
		return domain.OIDCSettings{}, err
	}

	toWrite := make(map[string]string, 14)

	if !s.cfg.OIDC.FromEnv["clientSecret"] && strings.TrimSpace(upd.ClientSecret) != "" {
		if s.cfg.AppSecret == "" {
			return domain.OIDCSettings{}, fmt.Errorf("%w: FATHOM_APP_SECRET must be configured to store client secret", domain.ErrValidation)
		}
		enc, err := crypto.Encrypt(upd.ClientSecret, s.cfg.AppSecret)
		if err != nil {
			return domain.OIDCSettings{}, fmt.Errorf("encrypt OIDC client secret: %w", err)
		}
		toWrite[ssoKeyClientSecretEnc] = enc
	}

	fields := []struct {
		envField string
		dbKey    string
		value    string
	}{
		{"issuer", ssoKeyIssuer, issuer},
		{"clientId", ssoKeyClientID, clientID},
		{"scopes", ssoKeyScopes, scopes},
		{"emailClaim", ssoKeyEmailClaim, emailClaim},
		{"nameClaim", ssoKeyNameClaim, nameClaim},
		{"usernameClaim", ssoKeyUsernameClaim, usernameClaim},
		{"groupsClaim", ssoKeyGroupsClaim, groupsClaim},
		{"adminGroup", ssoKeyAdminGroup, adminGroup},
		{"userGroup", ssoKeyUserGroup, userGroup},
		{"viewerGroup", ssoKeyViewerGroup, viewerGroup},
		{"teamPrefix", ssoKeyTeamPrefix, teamPrefix},
		{"requireGroup", ssoKeyRequireGroup, strconv.FormatBool(upd.RequireGroup)},
		{"autoProvision", ssoKeyAutoProvision, strconv.FormatBool(upd.AutoProvision)},
	}

	for _, f := range fields {
		if s.cfg.OIDC.FromEnv[f.envField] {
			continue
		}
		toWrite[f.dbKey] = f.value
	}

	if err := s.store.SetAppSettings(ctx, toWrite); err != nil {
		return domain.OIDCSettings{}, err
	}

	return s.GetOIDCSettings(ctx, p)
}
