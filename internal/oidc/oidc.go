// Package oidc implements OpenID Connect discovery, PKCE Authorization Code login,
// ID token verification, and claim extraction (including IdP groups).
package oidc

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/coreos/go-oidc/v3/oidc"
	"golang.org/x/oauth2"
)

const maxOIDCResponseBytes = 1 << 20 // 1 MiB

var (
	cgnatPrefix     = netip.MustParsePrefix("100.64.0.0/10")
	awsMetadataIPv4 = netip.MustParseAddr("169.254.169.254")
	awsMetadataIPv6 = netip.MustParseAddr("fd00:ec2::254")
)

// Claims contains verified identity and group claims extracted from an OIDC login.
type Claims struct {
	Issuer      string
	Subject     string
	Username    string
	Email       string
	DisplayName string
	Groups      []string
}

// ClientConfig configures a dynamic OIDC relying-party client.
type ClientConfig struct {
	Issuer          string
	ClientID        string
	ClientSecret    string
	RedirectURL     string
	Scopes          []string
	EmailClaim      string
	NameClaim       string
	UsernameClaim   string
	GroupsClaim     string
	BlockPrivateIPs bool
}

// Provider abstracts OIDC login & callback verification for production and testing.
type Provider interface {
	IsConfigured(ctx context.Context) bool
	AuthCodeURL(ctx context.Context, state, nonce, codeChallenge string) (string, error)
	ExchangeAndVerify(ctx context.Context, code, codeVerifier, expectedNonce string) (Claims, error)
	EndSessionURL(ctx context.Context, postLogoutRedirectURI string) string
}

// Resolver supplies effective ClientConfig (merging DB /admin/sso + env overrides).
type Resolver func(ctx context.Context) (ClientConfig, error)

type providerSnapshot struct {
	cfg          ClientConfig
	provider     *oidc.Provider
	verifier     *oidc.IDTokenVerifier
	oauth2Cfg    oauth2.Config
	httpClient   *http.Client
	endSessionEP string
}

// CoreOSProvider implements Provider using go-oidc/v3 discovery & JWKS verification,
// lazily refreshing when SSO settings change.
type CoreOSProvider struct {
	resolve Resolver
	client  *http.Client

	mu           sync.Mutex
	cachedKey    string
	provider     *oidc.Provider
	verifier     *oidc.IDTokenVerifier
	oauth2Cfg    oauth2.Config
	httpClient   *http.Client
	endSessionEP string
}

// NewCoreOSProvider constructs a lazy-discovering OIDC provider backed by resolve.
func NewCoreOSProvider(resolve Resolver, httpClient *http.Client) *CoreOSProvider {
	if httpClient == nil {
		httpClient = &http.Client{Timeout: 15 * time.Second}
	}
	return &CoreOSProvider{
		resolve: resolve,
		client:  httpClient,
	}
}

// ValidateIssuerURL validates an OIDC issuer URL for scheme, userinfo, and SSRF safety.
// Cloud metadata / link-local IPs and userinfo credentials are always rejected.
// HTTPS is required unless the target is loopback or blockPrivateIPs is false (homelab LAN mode).
func ValidateIssuerURL(raw string, blockPrivateIPs bool) (string, error) {
	trimmed := strings.TrimRight(strings.TrimSpace(raw), "/")
	if trimmed == "" {
		return "", errors.New("OIDC issuer URL must not be empty")
	}
	if strings.ContainsAny(trimmed, " \t\r\n\x00") {
		return "", errors.New("OIDC issuer URL must not contain whitespace or control characters")
	}
	u, err := url.Parse(trimmed)
	if err != nil {
		return "", fmt.Errorf("invalid OIDC issuer URL: %w", err)
	}
	if u.User != nil || strings.Contains(u.Host, "@") {
		return "", errors.New("OIDC issuer URL must not contain userinfo")
	}
	host := strings.TrimSpace(u.Hostname())
	if u.Host == "" || host == "" {
		return "", errors.New("OIDC issuer URL host is required")
	}

	if addr, err := netip.ParseAddr(host); err == nil {
		if isBlockedAddr(addr, blockPrivateIPs) {
			return "", errors.New("OIDC issuer URL resolves to a blocked IP range")
		}
	}

	scheme := strings.ToLower(u.Scheme)
	switch scheme {
	case "https":
		return trimmed, nil
	case "http":
		if blockPrivateIPs {
			return "", errors.New("OIDC issuer URL must use https://")
		}
		return trimmed, nil
	default:
		return "", errors.New("OIDC issuer URL scheme must be http or https")
	}
}

func isBlockedAddr(addr netip.Addr, blockPrivateIPs bool) bool {
	if !addr.IsValid() {
		return true
	}
	addr = addr.Unmap()
	if addr.IsLinkLocalUnicast() || addr.IsLinkLocalMulticast() || addr.IsMulticast() || addr.IsUnspecified() {
		return true
	}
	if addr == awsMetadataIPv4 || addr == awsMetadataIPv6 {
		return true
	}
	if blockPrivateIPs {
		if addr.IsLoopback() || addr.IsPrivate() || cgnatPrefix.Contains(addr) {
			return true
		}
	}
	return false
}

type limitedTransport struct {
	base     http.RoundTripper
	maxBytes int64
}

func (t *limitedTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	resp, err := t.base.RoundTrip(req)
	if err != nil || resp == nil || resp.Body == nil {
		return resp, err
	}
	orig := resp.Body
	resp.Body = struct {
		io.Reader
		io.Closer
	}{
		Reader: io.LimitReader(orig, t.maxBytes),
		Closer: orig,
	}
	return resp, nil
}

func newSafeHTTPClient(base *http.Client, blockPrivateIPs bool) *http.Client {
	timeout := 15 * time.Second
	var baseTransport *http.Transport
	var fallbackRT http.RoundTripper

	if base != nil {
		if base.Timeout > 0 {
			timeout = base.Timeout
		}
		if tr, ok := base.Transport.(*http.Transport); ok && tr != nil {
			baseTransport = tr.Clone()
		} else if base.Transport != nil {
			fallbackRT = base.Transport
		}
	}

	var rt http.RoundTripper
	if fallbackRT != nil {
		rt = &limitedTransport{base: fallbackRT, maxBytes: maxOIDCResponseBytes}
	} else {
		if baseTransport == nil {
			if defTr, ok := http.DefaultTransport.(*http.Transport); ok {
				baseTransport = defTr.Clone()
			} else {
				baseTransport = &http.Transport{}
			}
		}
		dialer := &net.Dialer{
			Timeout:   10 * time.Second,
			KeepAlive: 30 * time.Second,
		}
		baseTransport.Proxy = nil
		baseTransport.DialContext = func(ctx context.Context, network, address string) (net.Conn, error) {
			host, port, err := net.SplitHostPort(address)
			if err != nil {
				return nil, err
			}
			ips, err := net.DefaultResolver.LookupIPAddr(ctx, host)
			if err != nil {
				return nil, err
			}
			if len(ips) == 0 {
				return nil, errors.New("oidc dial: no addresses resolved")
			}
			allowed := make([]net.IPAddr, 0, len(ips))
			for _, ip := range ips {
				addr, ok := netip.AddrFromSlice(ip.IP)
				if !ok || isBlockedAddr(addr, blockPrivateIPs) {
					return nil, fmt.Errorf("oidc dial: blocked destination IP %s", ip.IP.String())
				}
				allowed = append(allowed, ip)
			}
			var lastErr error
			for _, ip := range allowed {
				conn, err := dialer.DialContext(ctx, network, net.JoinHostPort(ip.String(), port))
				if err == nil {
					return conn, nil
				}
				lastErr = err
			}
			return nil, lastErr
		}
		rt = &limitedTransport{base: baseTransport, maxBytes: maxOIDCResponseBytes}
	}

	return &http.Client{
		Timeout:   timeout,
		Transport: rt,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= 5 {
				return errors.New("oidc: too many redirects")
			}
			if req.URL.User != nil || strings.Contains(req.URL.Host, "@") {
				return errors.New("oidc: redirect URL with userinfo disallowed")
			}
			if len(via) > 0 {
				prev := via[len(via)-1].URL
				if !strings.EqualFold(req.URL.Scheme, prev.Scheme) || !strings.EqualFold(req.URL.Host, prev.Host) {
					return errors.New("oidc: cross-host redirect disallowed")
				}
			}
			return nil
		},
	}
}

func (p *CoreOSProvider) IsConfigured(ctx context.Context) bool {
	cfg, err := p.resolve(ctx)
	return err == nil && cfg.Issuer != "" && cfg.ClientID != ""
}

func (p *CoreOSProvider) ensure(ctx context.Context) (providerSnapshot, error) {
	cfg, err := p.resolve(ctx)
	if err != nil {
		return providerSnapshot{}, err
	}
	if cfg.Issuer == "" || cfg.ClientID == "" {
		return providerSnapshot{}, errors.New("oidc provider is not configured")
	}
	validIssuer, err := ValidateIssuerURL(cfg.Issuer, cfg.BlockPrivateIPs)
	if err != nil {
		return providerSnapshot{}, err
	}
	cfg.Issuer = validIssuer

	key := fmt.Sprintf("%s|%s|%s|%s|%s|%t", cfg.Issuer, cfg.ClientID, cfg.ClientSecret, cfg.RedirectURL, strings.Join(cfg.Scopes, ","), cfg.BlockPrivateIPs)

	p.mu.Lock()
	defer p.mu.Unlock()
	if p.provider != nil && p.cachedKey == key {
		return providerSnapshot{
			cfg:          cfg,
			provider:     p.provider,
			verifier:     p.verifier,
			oauth2Cfg:    p.oauth2Cfg,
			httpClient:   p.httpClient,
			endSessionEP: p.endSessionEP,
		}, nil
	}

	safeClient := newSafeHTTPClient(p.client, cfg.BlockPrivateIPs)
	discCtx := oidc.ClientContext(ctx, safeClient)
	prov, err := oidc.NewProvider(discCtx, cfg.Issuer)
	if err != nil {
		return providerSnapshot{}, fmt.Errorf("oidc discovery: %w", err)
	}

	var meta struct {
		EndSessionEndpoint string `json:"end_session_endpoint"`
	}
	_ = prov.Claims(&meta)

	scopes := slices.Clone(cfg.Scopes)
	if len(scopes) == 0 {
		scopes = []string{oidc.ScopeOpenID, "profile", "email", "groups"}
	} else if !contains(scopes, oidc.ScopeOpenID) {
		scopes = append([]string{oidc.ScopeOpenID}, scopes...)
	}

	oaCfg := oauth2.Config{
		ClientID:     cfg.ClientID,
		ClientSecret: cfg.ClientSecret,
		RedirectURL:  cfg.RedirectURL,
		Endpoint:     prov.Endpoint(),
		Scopes:       scopes,
	}
	verifier := prov.Verifier(&oidc.Config{ClientID: cfg.ClientID})

	p.cachedKey = key
	p.provider = prov
	p.verifier = verifier
	p.oauth2Cfg = oaCfg
	p.httpClient = safeClient
	p.endSessionEP = meta.EndSessionEndpoint

	return providerSnapshot{
		cfg:          cfg,
		provider:     prov,
		verifier:     verifier,
		oauth2Cfg:    oaCfg,
		httpClient:   safeClient,
		endSessionEP: meta.EndSessionEndpoint,
	}, nil
}

func (p *CoreOSProvider) AuthCodeURL(ctx context.Context, state, nonce, codeChallenge string) (string, error) {
	snap, err := p.ensure(ctx)
	if err != nil {
		return "", err
	}
	opts := []oauth2.AuthCodeOption{
		oidc.Nonce(nonce),
		oauth2.SetAuthURLParam("code_challenge", codeChallenge),
		oauth2.SetAuthURLParam("code_challenge_method", "S256"),
	}
	return snap.oauth2Cfg.AuthCodeURL(state, opts...), nil
}

func (p *CoreOSProvider) ExchangeAndVerify(ctx context.Context, code, codeVerifier, expectedNonce string) (Claims, error) {
	if strings.TrimSpace(expectedNonce) == "" {
		return Claims{}, errors.New("oidc expected nonce is required")
	}

	snap, err := p.ensure(ctx)
	if err != nil {
		return Claims{}, err
	}

	exCtx := oidc.ClientContext(ctx, snap.httpClient)
	token, err := snap.oauth2Cfg.Exchange(exCtx, code, oauth2.SetAuthURLParam("code_verifier", codeVerifier))
	if err != nil {
		return Claims{}, fmt.Errorf("oidc token exchange: %w", err)
	}

	rawIDToken, ok := token.Extra("id_token").(string)
	if !ok || rawIDToken == "" {
		return Claims{}, errors.New("oidc response missing id_token")
	}

	idToken, err := snap.verifier.Verify(exCtx, rawIDToken)
	if err != nil {
		return Claims{}, fmt.Errorf("verify id_token: %w", err)
	}
	if idToken.Nonce != expectedNonce {
		return Claims{}, errors.New("oidc nonce mismatch")
	}

	var rawClaims map[string]json.RawMessage
	if err := idToken.Claims(&rawClaims); err != nil {
		return Claims{}, fmt.Errorf("decode id_token claims: %w", err)
	}

	// Merge UserInfo claims as fallback when IdP omits groups/profile from id_token.
	if snap.provider != nil {
		if ui, err := snap.provider.UserInfo(exCtx, oauth2.StaticTokenSource(token)); err == nil {
			var uiClaims map[string]json.RawMessage
			if err := ui.Claims(&uiClaims); err == nil {
				for k, v := range uiClaims {
					if _, exists := rawClaims[k]; !exists {
						rawClaims[k] = v
					}
				}
			}
		}
	}

	out := Claims{
		Issuer:      idToken.Issuer,
		Subject:     idToken.Subject,
		Email:       readStringClaim(rawClaims, snap.cfg.EmailClaim, "email"),
		DisplayName: readStringClaim(rawClaims, snap.cfg.NameClaim, "name"),
		Username:    readStringClaim(rawClaims, snap.cfg.UsernameClaim, "preferred_username"),
		Groups:      readStringSliceClaim(rawClaims, snap.cfg.GroupsClaim, "groups"),
	}
	if out.Username == "" {
		if out.Email != "" {
			out.Username = out.Email
		} else {
			out.Username = out.Subject
		}
	}
	if out.DisplayName == "" {
		out.DisplayName = out.Username
	}
	return out, nil
}

func (p *CoreOSProvider) EndSessionURL(ctx context.Context, postLogoutRedirectURI string) string {
	snap, err := p.ensure(ctx)
	if err != nil || snap.endSessionEP == "" {
		return ""
	}
	u, err := url.Parse(snap.endSessionEP)
	if err != nil {
		return ""
	}
	q := u.Query()
	if snap.cfg.ClientID != "" {
		q.Set("client_id", snap.cfg.ClientID)
	}
	if postLogoutRedirectURI != "" {
		q.Set("post_logout_redirect_uri", postLogoutRedirectURI)
	}
	u.RawQuery = q.Encode()
	return u.String()
}

func readStringClaim(claims map[string]json.RawMessage, preferred, fallback string) string {
	for _, key := range []string{preferred, fallback} {
		if key == "" {
			continue
		}
		if raw, ok := claims[key]; ok {
			var s string
			if err := json.Unmarshal(raw, &s); err == nil && strings.TrimSpace(s) != "" {
				return strings.TrimSpace(s)
			}
		}
	}
	return ""
}

func readStringSliceClaim(claims map[string]json.RawMessage, preferred, fallback string) []string {
	for _, key := range []string{preferred, fallback} {
		if key == "" {
			continue
		}
		raw, ok := claims[key]
		if !ok {
			continue
		}
		var list []string
		if err := json.Unmarshal(raw, &list); err == nil {
			out := make([]string, 0, len(list))
			for _, item := range list {
				if t := strings.TrimSpace(item); t != "" {
					out = append(out, t)
				}
			}
			return out
		}
		var single string
		if err := json.Unmarshal(raw, &single); err == nil && strings.TrimSpace(single) != "" {
			return []string{strings.TrimSpace(single)}
		}
	}
	return nil
}

func contains(list []string, target string) bool {
	for _, item := range list {
		if item == target {
			return true
		}
	}
	return false
}
