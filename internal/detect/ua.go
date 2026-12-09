package detect

import "strings"

const maxUAFieldRunes = 20

// UAInfo holds normalized browser, operating system, and device category values
// extracted from a User-Agent string.
type UAInfo struct {
	Browser string
	OS      string
	Device  string
}

type browserKind uint8

const (
	browserNone browserKind = iota
	browserCurl
	browserSafari
	browserChrome
	browserIE
	browserFirefox
	browserFxiOS
	browserCriOS
	browserDuckDuckGo
	browserVivaldi
	browserYandex
	browserOpera
	browserSamsung
	browserEdge
	browserEdgeIOS
	browserEdgeChromium
)

type osKind uint8

const (
	osNone osKind = iota
	osLinux
	osBSD
	osMac
	osWindows
	osWindowsXP
	osWindowsVista
	osWindows7
	osWindows8
	osWindows81
	osWindows10
	osWindowsMobile
	osChromeOS
	osAndroid
	osIOS
)

// ParseUA parses ua (and optional screen dimension string such as "1920x1080")
// in a single pass to produce normalized Browser, OS, and Device fields.
func ParseUA(ua, screen string) UAInfo {
	if ua == "" {
		return UAInfo{}
	}

	var (
		browser browserKind
		os      osKind

		hasWebKit  bool
		hasSafari  bool
		hasIOS     bool
		hasAndroid bool
		isTablet   bool
		isMobile   bool
	)

	setBrowser := func(candidate browserKind) {
		if candidate > browser {
			browser = candidate
		}
	}
	setOS := func(candidate osKind) {
		if candidate > os {
			os = candidate
		}
	}

	for i := 0; i < len(ua); i++ {
		rest := ua[i:]
		switch asciiLower(ua[i]) {
		case 'a':
			if hasPrefixFold(rest, "android") {
				hasAndroid = true
				setOS(osAndroid)
			} else if hasPrefixFold(rest, "applewebkit") {
				hasWebKit = true
			}
		case 'b':
			if hasPrefixFold(rest, "blackberry") || hasPrefixFold(rest, "bb10") {
				isMobile = true
			}
		case 'c':
			if hasPrefixFold(rest, "chrome/") || hasPrefixFold(rest, "chromium/") {
				setBrowser(browserChrome)
			} else if hasPrefixFold(rest, "crios/") {
				setBrowser(browserCriOS)
			} else if hasPrefixFold(rest, "cros") {
				setOS(osChromeOS)
			} else if hasPrefixFold(rest, "cpu os") || hasPrefixFold(rest, "cpu iphone os") {
				hasIOS = true
				setOS(osIOS)
			} else if hasPrefixFold(rest, "curl/") {
				setBrowser(browserCurl)
			}
		case 'd':
			if hasPrefixFold(rest, "duckduckgo/") {
				setBrowser(browserDuckDuckGo)
			}
		case 'e':
			if hasPrefixFold(rest, "edg/") || hasPrefixFold(rest, "edga/") {
				setBrowser(browserEdgeChromium)
			} else if hasPrefixFold(rest, "edgios/") {
				setBrowser(browserEdgeIOS)
			} else if hasPrefixFold(rest, "edge/") {
				setBrowser(browserEdge)
			}
		case 'f':
			if hasPrefixFold(rest, "firefox/") {
				setBrowser(browserFirefox)
			} else if hasPrefixFold(rest, "fxios/") {
				setBrowser(browserFxiOS)
			} else if hasPrefixFold(rest, "freebsd") {
				setOS(osBSD)
			}
		case 'i':
			if hasPrefixFold(rest, "ipad") {
				hasIOS = true
				isTablet = true
				setOS(osIOS)
			} else if hasPrefixFold(rest, "iphone") || hasPrefixFold(rest, "ipod") {
				hasIOS = true
				isMobile = true
				setOS(osIOS)
			} else if hasPrefixFold(rest, "iemobile") {
				isMobile = true
				setBrowser(browserIE)
			}
		case 'k':
			if hasPrefixFold(rest, "kindle") {
				isTablet = true
			}
		case 'l':
			if hasPrefixFold(rest, "linux") {
				setOS(osLinux)
			}
		case 'm':
			if hasPrefixFold(rest, "mac os x") || hasPrefixFold(rest, "macintosh") {
				setOS(osMac)
			} else if hasPrefixFold(rest, "mobile") {
				isMobile = true
			} else if hasPrefixFold(rest, "msie ") {
				setBrowser(browserIE)
			}
		case 'n':
			if hasPrefixFold(rest, "netbsd") {
				setOS(osBSD)
			}
		case 'o':
			if hasPrefixFold(rest, "opr/") || hasPrefixFold(rest, "opera/") || hasPrefixFold(rest, "opt/") {
				setBrowser(browserOpera)
			} else if hasPrefixFold(rest, "opera mini") || hasPrefixFold(rest, "opera mobi") {
				isMobile = true
				setBrowser(browserOpera)
			} else if hasPrefixFold(rest, "openbsd") {
				setOS(osBSD)
			}
		case 'p':
			if hasPrefixFold(rest, "playbook") {
				isTablet = true
			}
		case 's':
			if hasPrefixFold(rest, "samsungbrowser/") {
				setBrowser(browserSamsung)
			} else if hasPrefixFold(rest, "safari/") {
				hasSafari = true
				setBrowser(browserSafari)
			} else if hasPrefixFold(rest, "silk/") {
				isTablet = true
			}
		case 't':
			if hasPrefixFold(rest, "tablet") {
				isTablet = true
			} else if hasPrefixFold(rest, "trident/") {
				setBrowser(browserIE)
			}
		case 'v':
			if hasPrefixFold(rest, "vivaldi/") {
				setBrowser(browserVivaldi)
			}
		case 'w':
			if hasPrefixFold(rest, "windows phone") {
				isMobile = true
				setOS(osWindowsMobile)
			} else if hasPrefixFold(rest, "windows nt 10.0") {
				setOS(osWindows10)
			} else if hasPrefixFold(rest, "windows nt 6.3") {
				setOS(osWindows81)
			} else if hasPrefixFold(rest, "windows nt 6.2") {
				setOS(osWindows8)
			} else if hasPrefixFold(rest, "windows nt 6.1") {
				setOS(osWindows7)
			} else if hasPrefixFold(rest, "windows nt 6.0") {
				setOS(osWindowsVista)
			} else if hasPrefixFold(rest, "windows nt 5.1") || hasPrefixFold(rest, "windows nt 5.2") {
				setOS(osWindowsXP)
			} else if hasPrefixFold(rest, "windows") {
				setOS(osWindows)
			}
		case 'x':
			if hasPrefixFold(rest, "x11") {
				setOS(osLinux)
			}
		case 'y':
			if hasPrefixFold(rest, "yabrowser/") {
				setBrowser(browserYandex)
			}
		}
	}

	browserName := resolveBrowserName(browser, hasIOS, hasWebKit, hasSafari)
	osName := resolveOSName(os)

	device := "desktop"
	switch {
	case isTablet || (hasAndroid && !isMobile):
		device = "tablet"
	case isMobile || hasIOS:
		device = "mobile"
	default:
		if width, ok := parseScreenWidth(screen); ok && width <= 1920 {
			device = "laptop"
		}
	}

	return UAInfo{
		Browser: truncateRunes(browserName, maxUAFieldRunes),
		OS:      truncateRunes(osName, maxUAFieldRunes),
		Device:  device,
	}
}

func resolveBrowserName(kind browserKind, hasIOS, hasWebKit, hasSafari bool) string {
	switch kind {
	case browserEdgeChromium:
		return "edge-chromium"
	case browserEdgeIOS:
		return "edge-ios"
	case browserEdge:
		return "edge"
	case browserSamsung:
		return "samsung"
	case browserOpera:
		return "opera"
	case browserYandex:
		return "yandexbrowser"
	case browserVivaldi:
		return "vivaldi"
	case browserDuckDuckGo:
		return "duckduckgo"
	case browserCriOS:
		return "crios"
	case browserFxiOS:
		return "fxios"
	case browserFirefox:
		return "firefox"
	case browserIE:
		return "ie"
	case browserChrome:
		return "chrome"
	case browserSafari:
		return "safari"
	case browserCurl:
		return "curl"
	default:
		if hasIOS && hasWebKit && !hasSafari {
			return "ios-webview"
		}
		return ""
	}
}

func resolveOSName(kind osKind) string {
	switch kind {
	case osIOS:
		return "iOS"
	case osAndroid:
		return "Android OS"
	case osChromeOS:
		return "Chrome OS"
	case osWindowsMobile:
		return "Windows Mobile"
	case osWindows10:
		return "Windows 10"
	case osWindows81:
		return "Windows 8.1"
	case osWindows8:
		return "Windows 8"
	case osWindows7:
		return "Windows 7"
	case osWindowsVista:
		return "Windows Vista"
	case osWindowsXP:
		return "Windows XP"
	case osWindows:
		return "Windows"
	case osMac:
		return "Mac OS"
	case osBSD:
		return "BSD"
	case osLinux:
		return "Linux"
	default:
		return ""
	}
}

func hasPrefixFold(s, lowerPrefix string) bool {
	if len(s) < len(lowerPrefix) {
		return false
	}
	for i := 0; i < len(lowerPrefix); i++ {
		if asciiLower(s[i]) != lowerPrefix[i] {
			return false
		}
	}
	return true
}

func parseScreenWidth(screen string) (int, bool) {
	trimmed := strings.TrimSpace(screen)
	if trimmed == "" {
		return 0, false
	}
	idx := strings.IndexAny(trimmed, "xX")
	part := trimmed
	if idx >= 0 {
		part = trimmed[:idx]
	}
	if part == "" {
		return 0, false
	}
	width := 0
	for i := 0; i < len(part); i++ {
		c := part[i]
		if c < '0' || c > '9' {
			return 0, false
		}
		width = width*10 + int(c-'0')
	}
	if width <= 0 {
		return 0, false
	}
	return width, true
}
