package service

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/netip"
	"net/url"
	"regexp"
	"strconv"
	"strings"

	"github.com/crueber/fathom/internal/domain"
	"github.com/google/uuid"
)

const maxParsedStackFrames = 50

var (
	jwtPattern       = regexp.MustCompile(`\beyJ[A-Za-z0-9_-]*\.eyJ[A-Za-z0-9_-]*\.[A-Za-z0-9_-]+\b`)
	authHdrPattern   = regexp.MustCompile(`(?i)\b(Authorization\s*:\s*)(?:(?:Bearer|Basic|Token)\s+)?(?:\[[^\s\]]+\]|[^\s,;'"}\]]+)`)
	bearerPattern    = regexp.MustCompile(`(?i)\bBearer\s+[A-Za-z0-9\-._~+/]+=*`)
	secretTokPattern = regexp.MustCompile(`\b(?:fathom_[A-Za-z0-9_-]+|sk_[a-zA-Z0-9_-]{8,}|ghp_[a-zA-Z0-9]{10,}|AIza[0-9A-Za-z_-]{20,}|AKIA[0-9A-Z]{16}|xox[baprs]-[0-9A-Za-z-]+)`)
	querySecPattern  = regexp.MustCompile(`(?i)\b(access_token|api_?key|client_?secret|session_?id|password|passwd|secret|token|bearer|auth|code|key|jwt)=[^&\s#'"]+`)
	emailPattern     = regexp.MustCompile(`[a-zA-Z0-9._%+\-]+@[a-zA-Z0-9.\-]+\.[a-zA-Z]{2,}`)
	ipv6CandPattern  = regexp.MustCompile(`(?:[0-9a-fA-F]{0,4}:){2,7}(?:[0-9a-fA-F]{0,4}|(?:\d{1,3}\.){3}\d{1,3})`)
	ipv4Pattern      = regexp.MustCompile(`\b(?:(?:25[0-5]|2[0-4]\d|1?\d?\d)\.){3}(?:25[0-5]|2[0-4]\d|1?\d?\d)\b`)
	cardCandPattern  = regexp.MustCompile(`\b\d(?:[ -]?\d){12,18}\b`)
	cardGroupPattern = regexp.MustCompile(`^(?:\d{4}(?:[ -]\d{4}){2,3}(?:[ -]\d{1,4})?|\d{4}[ -]\d{6}[ -]\d{5})$`)
	phonePattern     = regexp.MustCompile(`(?:\+[1-9](?:[ .()-]*\d){6,14}|\(\d{2,4}\)[ .-]?\d{3,4}[ .-]\d{3,4}|\d{2,4}(?:[ .-]\d{3,4}){2,3})`)

	uuidPattern    = regexp.MustCompile(`(?i)\b[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}\b`)
	hexAddrPattern = regexp.MustCompile(`\b0x[0-9a-fA-F]+\b`)
	longNumPattern = regexp.MustCompile(`\b\d{4,}`)
)

// ScrubPII redacts emails, bearer/authorization headers, JWTs, known API secret tokens,
// sensitive query parameters, IPv4/IPv6 addresses, credit-card-like digit runs, and phone numbers from s.
func ScrubPII(s string) string {
	if s == "" {
		return ""
	}
	out := jwtPattern.ReplaceAllString(s, "[jwt]")
	out = authHdrPattern.ReplaceAllString(out, "${1}[secret]")
	out = bearerPattern.ReplaceAllString(out, "Bearer [secret]")
	out = secretTokPattern.ReplaceAllString(out, "[secret]")
	out = querySecPattern.ReplaceAllString(out, "${1}=[redacted]")
	out = emailPattern.ReplaceAllString(out, "[email]")
	out = scrubIPv6(out)
	out = scrubIPv4(out)
	out = cardCandPattern.ReplaceAllStringFunc(out, func(match string) string {
		digits := stripCardSeparators(match)
		if len(digits) < 13 || len(digits) > 19 {
			return match
		}
		if passesLuhn(digits) || cardGroupPattern.MatchString(match) {
			return "[card]"
		}
		return match
	})
	out = scrubPhones(out)
	return out
}

func isASCIILetterOrDigit(b byte) bool {
	return (b >= '0' && b <= '9') || (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z')
}

func isASCIIDigit(b byte) bool {
	return b >= '0' && b <= '9'
}

func replaceMatchesByIndex(s string, indices [][]int, accept func(start, end int) (string, bool)) string {
	if len(indices) == 0 {
		return s
	}
	var b strings.Builder
	last := 0
	changed := false
	for _, loc := range indices {
		start, end := loc[0], loc[1]
		if start < last {
			continue
		}
		repl, ok := accept(start, end)
		if !ok {
			continue
		}
		if !changed {
			b.Grow(len(s))
			changed = true
		}
		b.WriteString(s[last:start])
		b.WriteString(repl)
		last = end
	}
	if !changed {
		return s
	}
	b.WriteString(s[last:])
	return b.String()
}

func scrubIPv6(s string) string {
	indices := ipv6CandPattern.FindAllStringIndex(s, -1)
	return replaceMatchesByIndex(s, indices, func(start, end int) (string, bool) {
		cand := s[start:end]
		if cand == "::" {
			return "", false
		}
		if start > 0 {
			prev := s[start-1]
			if isASCIILetterOrDigit(prev) || prev == '_' || prev == ':' || prev == '.' {
				return "", false
			}
		}
		if end < len(s) {
			next := s[end]
			if isASCIILetterOrDigit(next) || next == '_' || next == ':' {
				return "", false
			}
			if next == '.' && end+1 < len(s) && isASCIILetterOrDigit(s[end+1]) {
				return "", false
			}
		}
		addr, err := netip.ParseAddr(cand)
		if err != nil || !addr.Is6() {
			return "", false
		}
		return "[ip]", true
	})
}

func scrubIPv4(s string) string {
	indices := ipv4Pattern.FindAllStringIndex(s, -1)
	return replaceMatchesByIndex(s, indices, func(start, end int) (string, bool) {
		if start > 0 && s[start-1] == '.' {
			return "", false
		}
		if end+1 < len(s) && s[end] == '.' && isASCIIDigit(s[end+1]) {
			return "", false
		}
		return "[ip]", true
	})
}

func scrubPhones(s string) string {
	indices := phonePattern.FindAllStringIndex(s, -1)
	return replaceMatchesByIndex(s, indices, func(start, end int) (string, bool) {
		cand := s[start:end]
		if start > 0 {
			prev := s[start-1]
			if isASCIILetterOrDigit(prev) || prev == '_' {
				return "", false
			}
			if cand[0] != '+' && cand[0] != '(' && (prev == '-' || prev == '.') {
				return "", false
			}
		}
		if end < len(s) {
			next := s[end]
			if isASCIILetterOrDigit(next) || next == '_' || next == '-' {
				return "", false
			}
			if next == '.' && end+1 < len(s) && isASCIILetterOrDigit(s[end+1]) {
				return "", false
			}
		}
		digits := stripCardSeparators(cand)
		switch {
		case cand[0] == '+':
			if len(digits) < 7 || len(digits) > 15 {
				return "", false
			}
			if strings.Count(cand, "(") != strings.Count(cand, ")") {
				return "", false
			}
		case cand[0] == '(':
			if len(digits) < 9 || len(digits) > 15 {
				return "", false
			}
		default:
			if len(digits) < 10 || len(digits) > 15 {
				return "", false
			}
		}
		return "[phone]", true
	})
}

func stripCardSeparators(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c >= '0' && c <= '9' {
			b.WriteByte(c)
		}
	}
	return b.String()
}

func passesLuhn(digits string) bool {
	sum := 0
	alt := false
	for i := len(digits) - 1; i >= 0; i-- {
		d := int(digits[i] - '0')
		if d < 0 || d > 9 {
			return false
		}
		if alt {
			d *= 2
			if d > 9 {
				d -= 9
			}
		}
		sum += d
		alt = !alt
	}
	return sum%10 == 0
}

// NormalizeErrorMessageForFingerprint scrubs PII and normalizes volatile tokens
// (UUIDs, hex addresses, long numbers, and extra whitespace) for stable error grouping.
func NormalizeErrorMessageForFingerprint(msg string) string {
	scrubbed := ScrubPII(msg)
	scrubbed = uuidPattern.ReplaceAllString(scrubbed, "[uuid]")
	scrubbed = hexAddrPattern.ReplaceAllString(scrubbed, "[hex]")
	scrubbed = longNumPattern.ReplaceAllString(scrubbed, "[num]")
	fields := strings.Fields(scrubbed)
	return strings.Join(fields, " ")
}

// ParseStackTrace parses V8 and Firefox/Safari stack traces into structured frames
// capped at 50 frames, stripping query/fragment strings, scrubbing PII, and marking in-app frames.
func ParseStackTrace(raw string, websiteDomain string) []domain.ErrorFrame {
	if strings.TrimSpace(raw) == "" {
		return []domain.ErrorFrame{}
	}

	lines := strings.Split(raw, "\n")
	frames := make([]domain.ErrorFrame, 0, min(len(lines), maxParsedStackFrames))
	for _, line := range lines {
		if len(frames) >= maxParsedStackFrames {
			break
		}
		trimmed := strings.TrimSpace(line)
		if trimmed == "" {
			continue
		}
		frame, ok := parseStackLine(trimmed, websiteDomain)
		if !ok {
			continue
		}
		frames = append(frames, frame)
	}
	return frames
}

func parseStackLine(line string, websiteDomain string) (domain.ErrorFrame, bool) {
	var fn string
	var loc string

	switch {
	case strings.HasPrefix(line, "at "):
		rest := strings.TrimSpace(strings.TrimPrefix(line, "at "))
		if rest == "" {
			return domain.ErrorFrame{}, false
		}
		if idx := strings.Index(rest, " ("); idx >= 0 && strings.HasSuffix(rest, ")") {
			fn = strings.TrimSpace(rest[:idx])
			loc = strings.TrimSpace(rest[idx+2 : len(rest)-1])
		} else {
			loc = strings.TrimPrefix(rest, "async ")
			loc = strings.TrimSpace(loc)
		}
	default:
		atIdx := strings.IndexByte(line, '@')
		if atIdx < 0 {
			return domain.ErrorFrame{}, false
		}
		fn = strings.TrimSpace(line[:atIdx])
		loc = strings.TrimSpace(line[atIdx+1:])
		if loc == "" {
			return domain.ErrorFrame{}, false
		}
		// Reject prose lines containing '@' unless the right-hand side looks like a stack location.
		if !looksLikeStackLocation(loc) {
			return domain.ErrorFrame{}, false
		}
	}

	file, lineNum, colNum := splitLocationLineCol(loc)
	file = stripQueryAndFragment(file)
	file = ScrubPII(strings.TrimSpace(file))
	fn = ScrubPII(strings.TrimSpace(fn))

	return domain.ErrorFrame{
		Function: fn,
		File:     file,
		Line:     lineNum,
		Col:      colNum,
		InApp:    isInAppFrame(file, websiteDomain),
	}, true
}

func looksLikeStackLocation(loc string) bool {
	if strings.Contains(loc, "://") || strings.HasPrefix(loc, "/") || strings.HasPrefix(loc, "<") || strings.HasPrefix(loc, "[") {
		return true
	}
	if strings.ContainsAny(loc, "/:") {
		return true
	}
	return false
}

func splitLocationLineCol(loc string) (file string, lineNum, colNum int) {
	rest, n1, ok1 := splitTrailingColonInt(loc)
	if !ok1 {
		return loc, 0, 0
	}
	rest2, n2, ok2 := splitTrailingColonInt(rest)
	if ok2 {
		// Ensure rest2 wasn't just "http:" or "https:"
		if !strings.HasSuffix(rest2, "://") && rest2 != "http" && rest2 != "https" {
			return rest2, n2, n1
		}
	}
	// Single trailing :num — avoid treating scheme://host:port (with no path) as :line.
	if schemeIdx := strings.Index(rest, "://"); schemeIdx >= 0 {
		afterScheme := rest[schemeIdx+3:]
		if !strings.Contains(afterScheme, "/") {
			return loc, 0, 0
		}
	}
	return rest, n1, 0
}

func splitTrailingColonInt(s string) (prefix string, num int, ok bool) {
	colon := strings.LastIndexByte(s, ':')
	if colon <= 0 || colon == len(s)-1 {
		return s, 0, false
	}
	tail := s[colon+1:]
	for i := 0; i < len(tail); i++ {
		if tail[i] < '0' || tail[i] > '9' {
			return s, 0, false
		}
	}
	v, err := strconv.Atoi(tail)
	if err != nil {
		return s, 0, false
	}
	return s[:colon], v, true
}

func stripQueryAndFragment(file string) string {
	if idx := strings.IndexAny(file, "?#"); idx >= 0 {
		return file[:idx]
	}
	return file
}

func isInAppFrame(file string, websiteDomain string) bool {
	lf := strings.ToLower(strings.TrimSpace(file))
	if lf == "" {
		return false
	}
	for _, prefix := range []string{
		"chrome-extension://",
		"moz-extension://",
		"safari-extension://",
		"safari-web-extension://",
		"edge://",
		"about:",
		"<",
		"[",
	} {
		if strings.HasPrefix(lf, prefix) {
			return false
		}
	}
	if strings.Contains(lf, "/node_modules/") || strings.HasPrefix(lf, "node_modules/") {
		return false
	}
	if strings.HasPrefix(lf, "/") && !strings.HasPrefix(lf, "//") {
		return true
	}

	dom := normalizeDomainHost(websiteDomain)
	if dom == "" {
		return false
	}
	u, err := url.Parse(lf)
	if err != nil || u.Host == "" {
		return false
	}
	frameHost := strings.ToLower(u.Host)
	frameHostname := strings.ToLower(u.Hostname())
	domHostname := dom
	if h, _, hasPort := strings.Cut(dom, ":"); hasPort {
		domHostname = h
	}
	return frameHost == dom || frameHostname == domHostname
}

func normalizeDomainHost(raw string) string {
	d := strings.ToLower(strings.TrimSpace(raw))
	if d == "" {
		return ""
	}
	if strings.Contains(d, "://") {
		if u, err := url.Parse(d); err == nil && u.Host != "" {
			return strings.ToLower(u.Host)
		}
	}
	d = strings.TrimRight(d, "/")
	return d
}

// ComputeErrorFingerprint returns a deterministic v1 SHA-256 hex fingerprint
// over websiteID, errorType, normalized message, and top 3 stack frames.
func ComputeErrorFingerprint(websiteID uuid.UUID, errorType, message string, frames []domain.ErrorFrame) string {
	normMsg := NormalizeErrorMessageForFingerprint(message)
	errType := strings.TrimSpace(errorType)

	limit := min(3, len(frames))
	var topFrames strings.Builder
	for i := 0; i < limit; i++ {
		if i > 0 {
			topFrames.WriteByte('\n')
		}
		f := frames[i]
		fmt.Fprintf(&topFrames, "%s@%s:%d:%d", f.Function, f.File, f.Line, f.Col)
	}

	payload := "v1\n" + websiteID.String() + "\n" + errType + "\n" + normMsg + "\n" + topFrames.String()
	sum := sha256.Sum256([]byte(payload))
	return hex.EncodeToString(sum[:])
}

// DeterministicIssueID derives a stable UUIDv5 identifier for a website's error fingerprint.
func DeterministicIssueID(websiteID uuid.UUID, fingerprint string) uuid.UUID {
	return domain.DeterministicIssueID(websiteID, fingerprint)
}
