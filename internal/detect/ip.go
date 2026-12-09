package detect

import (
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"strings"
)

var trustedProxyPresets = map[string][]string{
	"loopback":  {"127.0.0.0/8", "::1/128"},
	"linklocal": {"169.254.0.0/16", "fe80::/10"},
	"private":   {"10.0.0.0/8", "172.16.0.0/12", "192.168.0.0/16", "fc00::/7"},
}

// ParseTrustedProxies parses CIDR ranges, single IP addresses, or preset names
// ("loopback", "linklocal", "private") into normalized *net.IPNet values.
func ParseTrustedProxies(cidrs []string) ([]*net.IPNet, error) {
	if len(cidrs) == 0 {
		return nil, nil
	}

	var out []*net.IPNet
	for _, raw := range cidrs {
		entry := strings.TrimSpace(raw)
		if entry == "" {
			continue
		}

		if preset, ok := trustedProxyPresets[strings.ToLower(entry)]; ok {
			for _, p := range preset {
				ipNet, err := parseIPOrCIDR(p)
				if err != nil {
					return nil, err
				}
				out = append(out, ipNet)
			}
			continue
		}

		ipNet, err := parseIPOrCIDR(entry)
		if err != nil {
			return nil, fmt.Errorf("invalid trusted proxy %q: %w", entry, err)
		}
		out = append(out, ipNet)
	}
	return out, nil
}

// ExtractIP determines the client's IP address from r.
//
// RemoteAddr is parsed first. When trustedProxies is empty or remoteAddr does not
// belong to a trusted proxy, remoteIP is returned directly without honoring any
// forwarding or custom IP headers. When remoteAddr belongs to a trusted proxy,
// customHeader (if configured and present) is checked first, then X-Forwarded-For
// is walked right-to-left skipping trusted proxies, falling back to X-Real-IP
// and RFC 7239 Forwarded for= parameters.
func ExtractIP(r *http.Request, customHeader string, trustedProxies []*net.IPNet) string {
	if r == nil {
		return ""
	}

	remoteAddr, ok := parseAddr(r.RemoteAddr)
	remoteIP := ""
	if ok {
		remoteIP = remoteAddr.String()
	}

	if len(trustedProxies) == 0 || !ok || !ipMatchesNets(remoteAddr, trustedProxies) {
		return remoteIP
	}

	if headerName := strings.TrimSpace(customHeader); headerName != "" {
		for _, val := range r.Header.Values(headerName) {
			if ip := firstValidIP(val); ip != "" {
				return ip
			}
		}
	}

	var trustedFallback string

	// 1. Walk X-Forwarded-For right-to-left, stripping trusted proxies.
	if xffValues := r.Header.Values("X-Forwarded-For"); len(xffValues) > 0 {
		var entries []string
		for _, v := range xffValues {
			for _, part := range strings.Split(v, ",") {
				if trimmed := strings.TrimSpace(part); trimmed != "" {
					entries = append(entries, trimmed)
				}
			}
		}
		if ip, fb := pickRightToLeft(entries, trustedProxies); ip != "" {
			return ip
		} else if fb != "" {
			trustedFallback = fb
		}
	}

	// 2. Fallback to X-Real-IP.
	for _, val := range r.Header.Values("X-Real-IP") {
		if addr, ok := parseAddr(val); ok {
			if !ipMatchesNets(addr, trustedProxies) {
				return addr.String()
			}
			if trustedFallback == "" {
				trustedFallback = addr.String()
			}
		}
	}

	// 3. Fallback to RFC 7239 Forwarded (for=).
	if fwdValues := r.Header.Values("Forwarded"); len(fwdValues) > 0 {
		var nodes []string
		for _, v := range fwdValues {
			nodes = append(nodes, parseForwardedFor(v)...)
		}
		if ip, fb := pickRightToLeft(nodes, trustedProxies); ip != "" {
			return ip
		} else if trustedFallback == "" && fb != "" {
			trustedFallback = fb
		}
	}

	if trustedFallback != "" {
		return trustedFallback
	}
	return remoteIP
}

// IsLocalOrPrivateIP reports whether ipStr is a valid loopback, private,
// link-local, multicast, or unspecified IP address. Invalid strings return false.
func IsLocalOrPrivateIP(ipStr string) bool {
	addr, ok := parseAddr(ipStr)
	if !ok {
		return false
	}
	return addr.IsLoopback() ||
		addr.IsPrivate() ||
		addr.IsLinkLocalUnicast() ||
		addr.IsLinkLocalMulticast() ||
		addr.IsMulticast() ||
		addr.IsUnspecified()
}

// Blocklist matches client IPs against configured single IPs, CIDR ranges, and ASNs.
type Blocklist struct {
	ips      map[netip.Addr]struct{}
	prefixes []netip.Prefix
	asns     map[uint]struct{}
}

// NewBlocklist builds a Blocklist from ignoreIPs (single IPs or CIDRs) and ignoreASNs.
func NewBlocklist(ignoreIPs []string, ignoreASNs []uint) (*Blocklist, error) {
	b := &Blocklist{
		ips:  make(map[netip.Addr]struct{}),
		asns: make(map[uint]struct{}, len(ignoreASNs)),
	}

	for _, raw := range ignoreIPs {
		entry := strings.TrimSpace(raw)
		if entry == "" {
			continue
		}
		if strings.Contains(entry, "/") {
			pfx, err := netip.ParsePrefix(entry)
			if err != nil {
				return nil, fmt.Errorf("invalid ignore CIDR %q: %w", entry, err)
			}
			addr := pfx.Addr()
			if addr.Is4In6() {
				unmapped := addr.Unmap()
				bits := pfx.Bits() - 96
				if bits < 0 {
					bits = 0
				}
				pfx = netip.PrefixFrom(unmapped, bits)
			}
			b.prefixes = append(b.prefixes, pfx.Masked())
			continue
		}

		addr, ok := parseAddr(entry)
		if !ok {
			return nil, fmt.Errorf("invalid ignore IP %q", entry)
		}
		b.ips[addr] = struct{}{}
	}

	for _, asn := range ignoreASNs {
		if asn > 0 {
			b.asns[asn] = struct{}{}
		}
	}

	return b, nil
}

// IsBlockedIP reports whether ipStr matches any blocked IP or CIDR in the blocklist.
func (b *Blocklist) IsBlockedIP(ipStr string) bool {
	if b == nil {
		return false
	}
	addr, ok := parseAddr(ipStr)
	if !ok {
		return false
	}
	if _, found := b.ips[addr]; found {
		return true
	}
	for _, pfx := range b.prefixes {
		if pfx.Contains(addr) {
			return true
		}
	}
	return false
}

// IsBlockedASN reports whether asn is in the blocklist.
func (b *Blocklist) IsBlockedASN(asn uint) bool {
	if b == nil || asn == 0 {
		return false
	}
	_, found := b.asns[asn]
	return found
}

func parseIPOrCIDR(entry string) (*net.IPNet, error) {
	if strings.Contains(entry, "/") {
		ip, ipNet, err := net.ParseCIDR(entry)
		if err != nil {
			return nil, err
		}
		if v4 := ip.To4(); v4 != nil {
			ipNet.IP = v4
			if len(ipNet.Mask) == net.IPv6len {
				ipNet.Mask = ipNet.Mask[12:]
			}
		}
		return ipNet, nil
	}

	addr, ok := parseAddr(entry)
	if !ok {
		return nil, fmt.Errorf("invalid IP address %q", entry)
	}
	ip := net.IP(addr.AsSlice())
	bits := 128
	if addr.Is4() {
		bits = 32
	}
	return &net.IPNet{
		IP:   ip,
		Mask: net.CIDRMask(bits, bits),
	}, nil
}

func parseAddr(raw string) (netip.Addr, bool) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return netip.Addr{}, false
	}

	// Handle direct IP or [IPv6] without port.
	if strings.HasPrefix(s, "[") && strings.HasSuffix(s, "]") {
		s = s[1 : len(s)-1]
	}
	if addr, err := netip.ParseAddr(s); err == nil {
		return addr.Unmap(), true
	}

	// Try host:port or [ipv6]:port.
	host, _, err := net.SplitHostPort(s)
	if err == nil {
		if addr, err := netip.ParseAddr(host); err == nil {
			return addr.Unmap(), true
		}
	}

	return netip.Addr{}, false
}

func firstValidIP(headerVal string) string {
	for _, part := range strings.Split(headerVal, ",") {
		if addr, ok := parseAddr(part); ok {
			return addr.String()
		}
	}
	return ""
}

func ipMatchesNets(addr netip.Addr, nets []*net.IPNet) bool {
	ip := net.IP(addr.AsSlice())
	for _, n := range nets {
		if n != nil && n.Contains(ip) {
			return true
		}
	}
	return false
}

// pickRightToLeft walks a proxy chain from nearest proxy (right) to client (left),
// returning the first valid untrusted IP. If an unparseable hop is encountered
// before an untrusted IP, walking stops so left-hand spoofed entries are ignored.
func pickRightToLeft(entries []string, trustedProxies []*net.IPNet) (untrusted string, fallback string) {
	for i := len(entries) - 1; i >= 0; i-- {
		addr, ok := parseAddr(entries[i])
		if !ok {
			break
		}
		if !ipMatchesNets(addr, trustedProxies) {
			return addr.String(), fallback
		}
		fallback = addr.String()
	}
	return "", fallback
}

// parseForwardedFor extracts `for=` node values from an RFC 7239 Forwarded header.
func parseForwardedFor(value string) []string {
	var nodes []string
	for _, element := range strings.Split(value, ",") {
		for _, param := range strings.Split(element, ";") {
			trimmed := strings.TrimSpace(param)
			if len(trimmed) < 4 || !strings.EqualFold(trimmed[:4], "for=") {
				continue
			}
			node := strings.TrimSpace(trimmed[4:])
			if len(node) >= 2 && node[0] == '"' && node[len(node)-1] == '"' {
				node = node[1 : len(node)-1]
			}
			if node == "" || strings.EqualFold(node, "unknown") || strings.HasPrefix(node, "_") {
				nodes = append(nodes, "")
			} else {
				nodes = append(nodes, node)
			}
			break
		}
	}
	return nodes
}
