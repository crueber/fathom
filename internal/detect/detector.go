package detect

import (
	"net"
	"net/http"
	"strings"

	"github.com/crueber/fathom/internal/config"
)

// ClientInfo holds the combined detection results for an incoming analytics event.
type ClientInfo struct {
	IP        string
	UserAgent string
	Browser   string
	OS        string
	Device    string
	Geo       GeoInfo
	IsBot     bool
	Blocked   bool
}

// Detector coordinates bot detection, client IP extraction, blocklisting,
// geolocation/ASN lookup, and user-agent parsing from runtime configuration.
type Detector struct {
	clientIPHeader  string
	trustedProxies  []*net.IPNet
	disableBotCheck bool
	blocklist       *Blocklist
	geo             *Geo
}

// New initializes a Detector from cfg, parsing trusted proxies and blocklists
// and opening optional GeoLite2 MMDB databases.
func New(cfg config.Config) (*Detector, error) {
	trustedProxies, err := ParseTrustedProxies(cfg.TrustedProxies)
	if err != nil {
		return nil, err
	}

	blocklist, err := NewBlocklist(cfg.IgnoreIPs, cfg.IgnoreASNs)
	if err != nil {
		return nil, err
	}

	geo, err := NewGeo(cfg.GeoLiteCityPath, cfg.GeoLiteASNPath)
	if err != nil {
		return nil, err
	}

	return &Detector{
		clientIPHeader:  cfg.ClientIPHeader,
		trustedProxies:  trustedProxies,
		disableBotCheck: cfg.DisableBotCheck,
		blocklist:       blocklist,
		geo:             geo,
	}, nil
}

// Close releases resources held by the Detector (such as MMDB file handles).
func (d *Detector) Close() error {
	if d == nil || d.geo == nil {
		return nil
	}
	return d.geo.Close()
}

// IsBot reports whether ua is a bot unless bot checking is disabled in config.
func (d *Detector) IsBot(ua string) bool {
	if d != nil && d.disableBotCheck {
		return false
	}
	return IsBot(ua)
}

// IsTrustedProxy reports whether r's immediate remote address matches any configured trusted proxy CIDR.
func (d *Detector) IsTrustedProxy(r *http.Request) bool {
	if d == nil || r == nil || len(d.trustedProxies) == 0 {
		return false
	}
	addr, ok := parseAddr(r.RemoteAddr)
	if !ok {
		return false
	}
	return ipMatchesNets(addr, d.trustedProxies)
}

// TrustedProxyCount returns the number of configured trusted proxy networks.
func (d *Detector) TrustedProxyCount() int {
	if d == nil {
		return 0
	}
	return len(d.trustedProxies)
}

// HasGeoCity reports whether the detector has a MaxMind City database loaded.
func (d *Detector) HasGeoCity() bool {
	if d == nil {
		return false
	}
	return d.geo.HasCity()
}

// HasGeoASN reports whether the detector has a MaxMind ASN database loaded.
func (d *Detector) HasGeoASN() bool {
	if d == nil {
		return false
	}
	return d.geo.HasASN()
}

// ExtractIP extracts the client IP from r using configured custom header and trusted proxies.
func (d *Detector) ExtractIP(r *http.Request) string {
	if d == nil {
		return ExtractIP(r, "", nil)
	}
	return ExtractIP(r, d.clientIPHeader, d.trustedProxies)
}

// IsBlockedIP reports whether ipStr matches the configured IP/CIDR blocklist.
func (d *Detector) IsBlockedIP(ipStr string) bool {
	if d == nil {
		return false
	}
	return d.blocklist.IsBlockedIP(ipStr)
}

// IsBlockedASN reports whether asn matches the configured ASN blocklist.
func (d *Detector) IsBlockedASN(asn uint) bool {
	if d == nil {
		return false
	}
	return d.blocklist.IsBlockedASN(asn)
}

// IsBlocked reports whether ipStr is blocked by IP/CIDR or by its resolved ASN.
func (d *Detector) IsBlocked(ipStr string) bool {
	if d == nil {
		return false
	}
	if d.blocklist.IsBlockedIP(ipStr) {
		return true
	}
	if d.geo != nil {
		if asn := d.geo.LookupASN(ipStr); asn > 0 && d.blocklist.IsBlockedASN(asn) {
			return true
		}
	}
	return false
}

// LookupLocation resolves GeoInfo for ipStr using CDN headers (when trustCDNHeaders is true)
// and optional MaxMind GeoLite2 databases.
func (d *Detector) LookupLocation(r *http.Request, ipStr string, trustCDNHeaders bool) GeoInfo {
	if d == nil {
		return (*Geo)(nil).LookupLocation(r, ipStr, trustCDNHeaders)
	}
	return d.geo.LookupLocation(r, ipStr, trustCDNHeaders)
}

// ParseUA parses a User-Agent and optional screen resolution into UAInfo.
func (d *Detector) ParseUA(ua, screen string) UAInfo {
	return ParseUA(ua, screen)
}

// Inspect runs full request detection using optional payload overrides.
// When overrideIP is non-empty, CDN geolocation headers are not trusted for that IP.
func (d *Detector) Inspect(r *http.Request, overrideIP, overrideUA, screen string) ClientInfo {
	ua := overrideUA
	if ua == "" && r != nil {
		ua = r.UserAgent()
	}

	ip := strings.TrimSpace(overrideIP)
	trustCDNHeaders := ip == "" && d.IsTrustedProxy(r)
	if ip == "" {
		ip = d.ExtractIP(r)
	} else if addr, ok := parseAddr(ip); ok {
		ip = addr.String()
	}

	geo := d.LookupLocation(r, ip, trustCDNHeaders)
	parsedUA := d.ParseUA(ua, screen)

	return ClientInfo{
		IP:        ip,
		UserAgent: ua,
		Browser:   parsedUA.Browser,
		OS:        parsedUA.OS,
		Device:    parsedUA.Device,
		Geo:       geo,
		IsBot:     d.IsBot(ua),
		Blocked:   d.IsBlockedIP(ip) || d.IsBlockedASN(geo.ASN),
	}
}
