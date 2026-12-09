package detect

import (
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"os"
	"strings"
	"sync"

	"github.com/oschwald/maxminddb-golang"
)

const (
	maxCountryRunes = 2
	maxRegionRunes  = 20
	maxCityRunes    = 50
)

// GeoInfo contains geolocation and Autonomous System metadata for a client IP.
type GeoInfo struct {
	Country string
	Region  string
	City    string
	ASN     uint
}

type cdnHeaderSet struct {
	country string
	region  string
	city    string
}

var cdnProviders = []cdnHeaderSet{
	{country: "cf-ipcountry", region: "cf-region-code", city: "cf-ipcity"},
	{country: "x-vercel-ip-country", region: "x-vercel-ip-country-region", city: "x-vercel-ip-city"},
	{country: "cloudfront-viewer-country", region: "cloudfront-viewer-country-region", city: "cloudfront-viewer-city"},
	{country: "eo-ipcountry", region: "eo-region-code", city: "eo-ipcity"},
}

type mmdbCityRecord struct {
	Country struct {
		ISOCode string `maxminddb:"iso_code"`
	} `maxminddb:"country"`
	RegisteredCountry struct {
		ISOCode string `maxminddb:"iso_code"`
	} `maxminddb:"registered_country"`
	Subdivisions []struct {
		ISOCode string `maxminddb:"iso_code"`
	} `maxminddb:"subdivisions"`
	City struct {
		Names map[string]string `maxminddb:"names"`
	} `maxminddb:"city"`
}

type mmdbASNRecord struct {
	AutonomousSystemNumber uint `maxminddb:"autonomous_system_number"`
}

// Geo resolves IP addresses to country, region, city, and ASN using CDN headers
// and optional MaxMind GeoLite2 MMDB databases.
type Geo struct {
	mu   sync.RWMutex
	city *maxminddb.Reader
	asn  *maxminddb.Reader
}

// NewGeo opens optional GeoLite2 City and ASN databases.
// Empty paths or missing files are treated as a safe no-op.
func NewGeo(cityPath, asnPath string) (*Geo, error) {
	cityReader, err := openOptionalMMDB(cityPath)
	if err != nil {
		return nil, err
	}

	asnReader, err := openOptionalMMDB(asnPath)
	if err != nil {
		if cityReader != nil {
			_ = cityReader.Close()
		}
		return nil, err
	}

	return &Geo{
		city: cityReader,
		asn:  asnReader,
	}, nil
}

// Close closes any open MaxMind database readers.
func (g *Geo) Close() error {
	if g == nil {
		return nil
	}

	g.mu.Lock()
	defer g.mu.Unlock()

	var errs []error
	if g.city != nil {
		if err := g.city.Close(); err != nil {
			errs = append(errs, err)
		}
		g.city = nil
	}
	if g.asn != nil {
		if err := g.asn.Close(); err != nil {
			errs = append(errs, err)
		}
		g.asn = nil
	}
	return errors.Join(errs...)
}

// HasCity reports whether a MaxMind City database reader is loaded.
func (g *Geo) HasCity() bool {
	if g == nil {
		return false
	}
	g.mu.RLock()
	defer g.mu.RUnlock()
	return g.city != nil
}

// HasASN reports whether a MaxMind ASN database reader is loaded.
func (g *Geo) HasASN() bool {
	if g == nil {
		return false
	}
	g.mu.RLock()
	defer g.mu.RUnlock()
	return g.asn != nil
}

// LookupASN returns the Autonomous System Number for ipStr if an ASN database is
// loaded and ipStr is a valid public IP, or 0 otherwise.
func (g *Geo) LookupASN(ipStr string) uint {
	if g == nil {
		return 0
	}
	addr, ok := parseAddr(ipStr)
	if !ok || IsLocalOrPrivateIP(addr.String()) {
		return 0
	}

	g.mu.RLock()
	asnReader := g.asn
	g.mu.RUnlock()

	if asnReader == nil {
		return 0
	}

	var rec mmdbASNRecord
	if err := asnReader.Lookup(net.IP(addr.AsSlice()), &rec); err != nil {
		return 0
	}
	return rec.AutonomousSystemNumber
}

// LookupLocation resolves GeoInfo for ipStr. When trustCDNHeaders is true and r
// is non-nil, standard CDN geolocation headers are checked first (supporting
// requests arriving via a trusted local reverse proxy or Cloudflare Tunnel even
// when ipStr is private/loopback) and enriched with ASN when ipStr is public.
// Otherwise, invalid, loopback, private, and link-local IPs return empty GeoInfo
// and public IPs fall back to MaxMind City/ASN MMDB lookups.
func (g *Geo) LookupLocation(r *http.Request, ipStr string, trustCDNHeaders bool) GeoInfo {
	addr, hasValidIP := parseAddr(ipStr)
	isPublicIP := hasValidIP && !IsLocalOrPrivateIP(addr.String())

	var asn uint
	if g != nil && isPublicIP {
		asn = g.lookupASNAddr(addr)
	}

	if trustCDNHeaders && r != nil {
		if cdnInfo, matched := lookupCDNHeaders(r); matched {
			cdnInfo.ASN = asn
			return cdnInfo
		}
	}

	if !isPublicIP {
		return GeoInfo{}
	}

	info := GeoInfo{ASN: asn}

	if g == nil {
		return info
	}

	g.mu.RLock()
	cityReader := g.city
	g.mu.RUnlock()

	if cityReader == nil {
		return info
	}

	var rec mmdbCityRecord
	if err := cityReader.Lookup(net.IP(addr.AsSlice()), &rec); err != nil {
		return info
	}

	country := rec.Country.ISOCode
	if country == "" {
		country = rec.RegisteredCountry.ISOCode
	}
	country = truncateRunes(strings.ToUpper(strings.TrimSpace(country)), maxCountryRunes)

	var subdivision string
	if len(rec.Subdivisions) > 0 {
		subdivision = strings.TrimSpace(rec.Subdivisions[0].ISOCode)
	}

	info.Country = country
	info.Region = formatRegion(country, subdivision)
	info.City = truncateRunes(strings.TrimSpace(rec.City.Names["en"]), maxCityRunes)
	return info
}

func (g *Geo) lookupASNAddr(addr interface{ AsSlice() []byte }) uint {
	g.mu.RLock()
	asnReader := g.asn
	g.mu.RUnlock()

	if asnReader == nil {
		return 0
	}
	var rec mmdbASNRecord
	if err := asnReader.Lookup(net.IP(addr.AsSlice()), &rec); err != nil {
		return 0
	}
	return rec.AutonomousSystemNumber
}

func lookupCDNHeaders(r *http.Request) (GeoInfo, bool) {
	for _, p := range cdnProviders {
		rawCountry := strings.TrimSpace(decodeHeaderValue(r.Header.Get(p.country)))
		if rawCountry == "" {
			continue
		}
		country := strings.ToUpper(rawCountry)
		if country == "XX" || country == "T1" {
			continue
		}
		country = truncateRunes(country, maxCountryRunes)
		region := formatRegion(country, strings.TrimSpace(decodeHeaderValue(r.Header.Get(p.region))))
		city := truncateRunes(strings.TrimSpace(decodeHeaderValue(r.Header.Get(p.city))), maxCityRunes)
		return GeoInfo{
			Country: country,
			Region:  region,
			City:    city,
		}, true
	}
	return GeoInfo{}, false
}

func openOptionalMMDB(path string) (*maxminddb.Reader, error) {
	cleaned := strings.TrimSpace(path)
	if cleaned == "" {
		return nil, nil
	}
	reader, err := maxminddb.Open(cleaned)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, fmt.Errorf("open maxmind database %q: %w", cleaned, err)
	}
	return reader, nil
}

func formatRegion(country, subdivision string) string {
	if country == "" || subdivision == "" {
		return ""
	}
	if strings.Contains(subdivision, "-") {
		return truncateRunes(subdivision, maxRegionRunes)
	}
	return truncateRunes(country+"-"+subdivision, maxRegionRunes)
}

func decodeHeaderValue(val string) string {
	if val == "" || !strings.Contains(val, "%") {
		return val
	}
	decoded, err := url.PathUnescape(val)
	if err != nil {
		return val
	}
	return decoded
}

func truncateRunes(s string, maxRunes int) string {
	if maxRunes <= 0 || len(s) <= maxRunes {
		return s
	}
	count := 0
	for i := range s {
		if count == maxRunes {
			return s[:i]
		}
		count++
	}
	return s
}
