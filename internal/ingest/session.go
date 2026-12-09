package ingest

import (
	"context"
	"crypto/sha512"
	"encoding/hex"
	"strconv"
	"strings"
	"time"

	"github.com/crueber/fathom/internal/store"
	"github.com/google/uuid"
)

const visitTimeoutSeconds int64 = 1800

// DeterministicUUID computes an Umami v3.5 deterministic UUIDv5
// (uuid.NewSHA1(uuid.NameSpaceDNS, []byte(hashHex))) over sha512(args + secretHex).
func DeterministicUUID(secretHex string, args ...string) uuid.UUID {
	h := sha512.New()
	for _, a := range args {
		_, _ = h.Write([]byte(a))
	}
	_, _ = h.Write([]byte(secretHex))
	hashHex := hex.EncodeToString(h.Sum(nil))
	return uuid.NewSHA1(uuid.NameSpaceDNS, []byte(hashHex))
}

func sha512Hex(s string) string {
	sum := sha512.Sum512([]byte(s))
	return hex.EncodeToString(sum[:])
}

// ComputeSalt derives the session rotation salt in UTC according to rotation,
// optionally folding in clientSalt when enableClientSalt is true.
func ComputeSalt(rotation string, at time.Time, clientSalt string, enableClientSalt bool) string {
	utc := at.UTC()
	trimmed := strings.TrimSpace(rotation)

	var rawBase string
	switch strings.ToLower(trimmed) {
	case "day", "daily":
		startOfDay := time.Date(utc.Year(), utc.Month(), utc.Day(), 0, 0, 0, 0, time.UTC)
		rawBase = startOfDay.Format("2006-01-02T15:04:05.000Z")
	case "week", "weekly":
		weekday := int(utc.Weekday()) // Sunday == 0
		startOfWeek := time.Date(utc.Year(), utc.Month(), utc.Day()-weekday, 0, 0, 0, 0, time.UTC)
		rawBase = startOfWeek.Format("2006-01-02T15:04:05.000Z")
	case "", "month", "monthly":
		startOfMonth := time.Date(utc.Year(), utc.Month(), 1, 0, 0, 0, 0, time.UTC)
		rawBase = startOfMonth.Format("2006-01-02T15:04:05.000Z")
	default:
		rawBase = trimmed
	}

	baseSalt := sha512Hex(rawBase)
	if enableClientSalt && clientSalt != "" {
		return sha512Hex(baseSalt + clientSalt)
	}
	return baseSalt
}

func startOfHourUTC(at time.Time) string {
	utc := at.UTC()
	h := time.Date(utc.Year(), utc.Month(), utc.Day(), utc.Hour(), 0, 0, 0, time.UTC)
	return h.Format("2006-01-02T15:04:05.000Z")
}

// SessionResolution holds the resolved session/visit IDs and updated cache claims.
type SessionResolution struct {
	SessionID uuid.UUID
	VisitID   uuid.UUID
	Claims    CacheClaims
}

// ResolveSession resolves deterministic sessionId and visitId for a request,
// performing 30-minute (1800s) visit rollover unless historical is true, and
// atomically claiming an anonymous session on distinctId drift when the IP/UA
// fingerprint matches.
func (s *Ingestor) ResolveSession(
	ctx context.Context,
	websiteID uuid.UUID,
	ip string,
	ua string,
	distinctID string,
	clientSalt string,
	createdAt time.Time,
	historical bool,
	claims *CacheClaims,
) (SessionResolution, error) {
	sessionSalt := ComputeSalt(s.cfg.SaltRotation, createdAt, clientSalt, s.cfg.EnableClientSalt)
	anonSessionID := DeterministicUUID(s.secretHex, websiteID.String(), ip, ua, sessionSalt)

	var (
		sessionID     uuid.UUID
		visitID       uuid.UUID
		sessionLinkID string
		cachedValid   bool
		cachedSessID  uuid.UUID
		cachedVisitID uuid.UUID
	)

	if claims != nil && claims.WebsiteID == websiteID.String() {
		sid, err1 := uuid.Parse(claims.SessionID)
		vid, err2 := uuid.Parse(claims.VisitID)
		if err1 == nil && err2 == nil && sid != uuid.Nil && vid != uuid.Nil {
			cachedValid = true
			cachedSessID = sid
			cachedVisitID = vid
		}
	}

	if cachedValid {
		switch {
		case distinctID == "":
			sessionID = cachedSessID
			sessionLinkID = claims.SessionLinkID
		case claims.SessionLinkID == distinctID:
			sessionID = cachedSessID
			sessionLinkID = distinctID
		case claims.SessionLinkID == "":
			// Session drift from anonymous to identified: claim anonymous session
			// only when the IP/UA fingerprint matches the cached anonymous session.
			if cachedSessID == anonSessionID {
				claimed, err := s.ing.ClaimAnonymousSession(ctx, store.ClaimSessionRequest{
					WebsiteID:  websiteID,
					SessionID:  cachedSessID,
					DistinctID: distinctID,
					CreatedAt:  createdAt,
				})
				if err != nil {
					return SessionResolution{}, err
				}
				if claimed {
					sessionID = cachedSessID
				} else {
					sessionID = DeterministicUUID(s.secretHex, websiteID.String(), distinctID, sessionSalt)
				}
			} else {
				sessionID = DeterministicUUID(s.secretHex, websiteID.String(), distinctID, sessionSalt)
			}
			sessionLinkID = distinctID
		default:
			// Different distinctID than the already-linked session: isolate into a new session.
			sessionID = DeterministicUUID(s.secretHex, websiteID.String(), distinctID, sessionSalt)
			sessionLinkID = distinctID
		}
	} else {
		if distinctID == "" {
			sessionID = anonSessionID
		} else {
			sessionID = DeterministicUUID(s.secretHex, websiteID.String(), distinctID, sessionSalt)
			sessionLinkID = distinctID
		}
	}

	var iat int64
	if historical {
		visitID = DeterministicUUID(s.secretHex, sessionID.String(), startOfHourUTC(createdAt))
		iat = createdAt.Unix()
	} else if cachedValid && sessionID == cachedSessID {
		elapsed := createdAt.Unix() - claims.IAT
		if elapsed >= 0 && elapsed < visitTimeoutSeconds {
			visitID = cachedVisitID
			iat = createdAt.Unix()
		} else {
			iat = createdAt.Unix()
			visitID = DeterministicUUID(s.secretHex, sessionID.String(), strconv.FormatInt(iat, 10))
			if visitID == cachedVisitID {
				visitID = DeterministicUUID(s.secretHex, sessionID.String(), strconv.FormatInt(iat, 10), "rollover")
			}
		}
	} else {
		iat = createdAt.Unix()
		visitID = DeterministicUUID(s.secretHex, sessionID.String(), strconv.FormatInt(iat, 10))
	}

	return SessionResolution{
		SessionID: sessionID,
		VisitID:   visitID,
		Claims: CacheClaims{
			WebsiteID:     websiteID.String(),
			SessionID:     sessionID.String(),
			VisitID:       visitID.String(),
			IAT:           iat,
			SessionLinkID: sessionLinkID,
			Type:          cacheTokenType,
		},
	}, nil
}
