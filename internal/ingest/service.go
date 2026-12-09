package ingest

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/crueber/fathom/internal/config"
	"github.com/crueber/fathom/internal/detect"
	"github.com/crueber/fathom/internal/domain"
	"github.com/crueber/fathom/internal/service"
	"github.com/crueber/fathom/internal/store"
	"github.com/google/uuid"
)

const (
	// EventTypePageView represents a page view event in website_events.
	EventTypePageView int16 = 1
	// EventTypeCustom represents a named custom event in website_events.
	EventTypeCustom int16 = 2
	// EventTypeLink is reserved for short-link click events (Phase 6).
	EventTypeLink int16 = 3
	// EventTypePixel is reserved for tracking-pixel hits (Phase 6).
	EventTypePixel int16 = 4
	// EventTypePerformance represents a Web Vitals performance event in website_events.
	EventTypePerformance int16 = 5

	websiteCacheTTL        = 60 * time.Second
	websiteNotFoundTTL     = 30 * time.Second
	maxWebsiteCacheEntries = 10_000
	maxBatchItems          = 500
	maxTimingMetric        = 1e9
	maxCLSMetric           = 1e6
)

var (
	// ErrWebsiteNotFound is returned when the target website UUID does not exist.
	ErrWebsiteNotFound = errors.New("website not found")
	// ErrInvalidWebsiteID is returned when website is missing or not a valid UUID.
	ErrInvalidWebsiteID = errors.New("invalid website id")
	// ErrInvalidEventType is returned when CollectRequest.Type is unrecognized.
	ErrInvalidEventType = errors.New("invalid event type")
	// ErrInvalidTimestamp is returned when payload.timestamp cannot be parsed.
	ErrInvalidTimestamp = errors.New("invalid timestamp")
	// ErrBlockedClient is returned when an IP/CIDR or ASN override is blocklisted.
	ErrBlockedClient = errors.New("client blocked")
	// ErrBotDetected is returned when an item UA override matches a bot signature.
	ErrBotDetected = errors.New("bot detected")
	// ErrUnauthorizedIdentify is returned when identify is attempted without valid website API key authorization.
	ErrUnauthorizedIdentify = errors.New("identify requires valid website API key authorization")
)

// CollectRequest is the envelope accepted by POST /api/send and elements of POST /api/batch.
type CollectRequest struct {
	Type    string         `json:"type"`
	Payload CollectPayload `json:"payload"`
}

// CollectPayload carries tracker event, identify, or performance fields.
type CollectPayload struct {
	Website   string         `json:"website"`
	Hostname  string         `json:"hostname"`
	Screen    string         `json:"screen"`
	Language  string         `json:"language"`
	Title     string         `json:"title"`
	URL       string         `json:"url"`
	Referrer  string         `json:"referrer"`
	Name      string         `json:"name"`
	Tag       string         `json:"tag"`
	ID        string         `json:"id"`
	Salt      string         `json:"salt"`
	Data      map[string]any `json:"data"`
	Timestamp any            `json:"timestamp,omitempty"`
	IP        string         `json:"ip,omitempty"`
	UserAgent string         `json:"userAgent,omitempty"`

	LCP      *float64 `json:"lcp,omitempty"`
	INP      *float64 `json:"inp,omitempty"`
	CLS      *float64 `json:"cls,omitempty"`
	FCP      *float64 `json:"fcp,omitempty"`
	TTFB     *float64 `json:"ttfb,omitempty"`
	Duration *float64 `json:"duration,omitempty"`

	ErrorType   string          `json:"errorType,omitempty"`
	Message     string          `json:"message,omitempty"`
	Stack       string          `json:"stack,omitempty"`
	Release     string          `json:"release,omitempty"`
	Environment string          `json:"environment,omitempty"`
	Severity    string          `json:"severity,omitempty"`
	Breadcrumbs json.RawMessage `json:"breadcrumbs,omitempty"`
	Context     json.RawMessage `json:"context,omitempty"`
}

// SendResponse is the JSON response returned for accepted /api/send payloads.
type SendResponse struct {
	Cache     string `json:"cache,omitempty"`
	SessionID string `json:"sessionId,omitempty"`
	VisitID   string `json:"visitId,omitempty"`
	OK        bool   `json:"ok,omitempty"`
	Deferred  string `json:"deferred,omitempty"`
	IssueID   string `json:"issueId,omitempty"`
}

// BatchErrorDetail describes a single failed item inside a /api/batch request.
type BatchErrorDetail struct {
	Index int    `json:"index"`
	Error string `json:"error"`
}

// BatchResponse is the JSON summary returned by POST /api/batch.
type BatchResponse struct {
	Size      int                `json:"size"`
	Processed int                `json:"processed"`
	Errors    int                `json:"errors"`
	Details   []BatchErrorDetail `json:"details"`
	Cache     string             `json:"cache,omitempty"`
}

type cachedWebsite struct {
	website   domain.Website
	notFound  bool
	expiresAt time.Time
}

type itemKind uint8

const (
	itemEvent itemKind = iota + 1
	itemIdentify
	itemError
)

type preparedItem struct {
	kind       itemKind
	event      *store.EventEnvelope
	identify   *store.IdentifyEnvelope
	rawError   *service.RawErrorInput
	res        SessionResolution
	cacheToken string
}

type geoCacheKey struct {
	ip       string
	trustCDN bool
}

// IdentityAuthorizer authorizes website API keys for identity-bearing ingestion requests.
type IdentityAuthorizer interface {
	AuthorizeWebsiteAPIKey(ctx context.Context, rawToken string, websiteID uuid.UUID) bool
}

// Ingestor coordinates bot-first request filtering, session resolution,
// payload enrichment, and batched persistence via store.EventIngestor.
type Ingestor struct {
	meta      store.MetadataStore
	ing       store.EventIngestor
	det       *detect.Detector
	cfg       config.Config
	secretKey []byte
	secretHex string

	cacheMu      sync.RWMutex
	websiteCache map[uuid.UUID]cachedWebsite

	phase7Mu     sync.RWMutex
	phase7       Phase7IngestService
	identityAuth IdentityAuthorizer
	recordPool   *RecordWorkerPool

	nowFn func() time.Time
}

// NewIngestor creates a new ingestion engine backed by meta, ing, det, and cfg.
func NewIngestor(meta store.MetadataStore, ing store.EventIngestor, det *detect.Detector, cfg config.Config) *Ingestor {
	secretKey := DeriveCacheHMACKey(cfg.AppSecret)
	secretHex := DeriveSecretHex(cfg.AppSecret)
	inst := &Ingestor{
		meta:         meta,
		ing:          ing,
		det:          det,
		cfg:          cfg,
		secretKey:    secretKey,
		secretHex:    secretHex,
		websiteCache: make(map[uuid.UUID]cachedWebsite),
		nowFn:        func() time.Time { return time.Now().UTC() },
	}
	inst.recordPool = NewRecordWorkerPool(cfg.RecordWorkers, cfg.RecordQueueSize, inst.persistReplayChunk)
	return inst
}

// SetPhase7Service wires Phase 7 replay, heatmap, and error ingestion operations onto Ingestor.
func (s *Ingestor) SetPhase7Service(svc Phase7IngestService) {
	s.phase7Mu.Lock()
	s.phase7 = svc
	s.phase7Mu.Unlock()
}

func (s *Ingestor) getPhase7() Phase7IngestService {
	s.phase7Mu.RLock()
	svc := s.phase7
	s.phase7Mu.RUnlock()
	return svc
}

// SetIdentityAuthorizer wires website API key authorization for identify and IP/UA override ingestion calls.
func (s *Ingestor) SetIdentityAuthorizer(auth IdentityAuthorizer) {
	s.phase7Mu.Lock()
	s.identityAuth = auth
	s.phase7Mu.Unlock()
}

func (s *Ingestor) getIdentityAuthorizer() IdentityAuthorizer {
	s.phase7Mu.RLock()
	auth := s.identityAuth
	s.phase7Mu.RUnlock()
	return auth
}

func extractBearerToken(r *http.Request) string {
	if r == nil {
		return ""
	}
	auth := strings.TrimSpace(r.Header.Get("Authorization"))
	if len(auth) < 7 || !strings.EqualFold(auth[:6], "bearer") {
		return ""
	}
	if auth[6] != ' ' && auth[6] != '\t' {
		return ""
	}
	return strings.TrimSpace(auth[7:])
}

func (s *Ingestor) isAuthorizedIdentity(ctx context.Context, r *http.Request, websiteID uuid.UUID) bool {
	auth := s.getIdentityAuthorizer()
	if auth == nil {
		return false
	}
	tok := extractBearerToken(r)
	if tok == "" {
		return false
	}
	return auth.AuthorizeWebsiteAPIKey(ctx, tok, websiteID)
}

func (s *Ingestor) persistReplayChunk(ctx context.Context, chunk domain.ReplayChunkInput) error {
	svc := s.getPhase7()
	if svc == nil {
		return nil
	}
	return svc.RecordReplayChunk(ctx, chunk)
}

func (s *Ingestor) prepareReplayChunk(chunk domain.ReplayChunkInput) (*replayReservation, error) {
	if s.recordPool == nil {
		return nil, ErrRecordPoolClosed
	}
	return s.recordPool.PrepareEnqueue(chunk)
}

func (s *Ingestor) enqueueReplayChunk(chunk domain.ReplayChunkInput) error {
	if s.recordPool == nil {
		return ErrRecordPoolClosed
	}
	return s.recordPool.Enqueue(chunk)
}

// BeginShutdown marks the ingestion replay pool as shutting down so new /api/record
// requests fail fast with 503 while queued chunks continue draining.
func (s *Ingestor) BeginShutdown() {
	if s.recordPool != nil {
		s.recordPool.BeginShutdown()
	}
}

func (s *Ingestor) isShuttingDown() bool {
	return s.recordPool == nil || s.recordPool.IsClosing()
}

// DroppedChunks returns the number of accepted replay chunks dropped on shutdown timeout.
func (s *Ingestor) DroppedChunks() int64 {
	if s.recordPool == nil {
		return 0
	}
	return s.recordPool.DroppedChunks()
}

// Flush waits until all queued replay chunks finish compressing and persisting.
func (s *Ingestor) Flush(ctx context.Context) error {
	if s.recordPool == nil {
		return nil
	}
	return s.recordPool.Flush(ctx)
}

// WaitIdle waits until all queued replay chunks finish compressing and persisting.
func (s *Ingestor) WaitIdle(ctx context.Context) error {
	return s.Flush(ctx)
}

// Close stops the replay worker pool, draining queued items up to ctx.
func (s *Ingestor) Close(ctx context.Context) error {
	if s.recordPool == nil {
		return nil
	}
	return s.recordPool.Close(ctx)
}

// Wait closes the replay worker pool and blocks until all workers exit.
func (s *Ingestor) Wait() {
	if s.recordPool == nil {
		return
	}
	s.recordPool.Wait()
}

func (s *Ingestor) now() time.Time {
	if s.nowFn != nil {
		return s.nowFn().UTC()
	}
	return time.Now().UTC()
}

// InvalidateWebsite evicts websiteID from the short-lived website lookup cache.
func (s *Ingestor) InvalidateWebsite(id uuid.UUID) {
	s.cacheMu.Lock()
	delete(s.websiteCache, id)
	s.cacheMu.Unlock()
}

func (s *Ingestor) verifyWebsite(ctx context.Context, websiteID uuid.UUID, claims *CacheClaims) error {
	if claims != nil && claims.WebsiteID == websiteID.String() {
		return nil
	}

	now := s.now()
	s.cacheMu.RLock()
	entry, ok := s.websiteCache[websiteID]
	s.cacheMu.RUnlock()
	if ok && now.Before(entry.expiresAt) {
		if entry.notFound {
			return ErrWebsiteNotFound
		}
		return nil
	}

	if s.meta == nil {
		return ErrWebsiteNotFound
	}
	w, err := s.meta.GetWebsiteByID(ctx, websiteID)
	if err != nil {
		if errors.Is(err, domain.ErrNotFound) {
			s.setWebsiteCacheEntry(websiteID, cachedWebsite{
				notFound:  true,
				expiresAt: s.now().Add(websiteNotFoundTTL),
			})
			return ErrWebsiteNotFound
		}
		return err
	}

	s.setWebsiteCacheEntry(websiteID, cachedWebsite{
		website:   w,
		expiresAt: s.now().Add(websiteCacheTTL),
	})
	return nil
}

func (s *Ingestor) setWebsiteCacheEntry(id uuid.UUID, entry cachedWebsite) {
	now := s.now()
	s.cacheMu.Lock()
	defer s.cacheMu.Unlock()
	if len(s.websiteCache) >= maxWebsiteCacheEntries {
		for k, v := range s.websiteCache {
			if !now.Before(v.expiresAt) {
				delete(s.websiteCache, k)
			}
		}
	}
	if len(s.websiteCache) >= maxWebsiteCacheEntries {
		for k := range s.websiteCache {
			delete(s.websiteCache, k)
			break
		}
	}
	s.websiteCache[id] = entry
}

// ProcessSend validates, enriches, and flushes a single /api/send payload.
func (s *Ingestor) ProcessSend(
	ctx context.Context,
	r *http.Request,
	headerIP string,
	headerUA string,
	incomingClaims *CacheClaims,
	req CollectRequest,
) (SendResponse, error) {
	item, err := s.prepareItem(ctx, r, headerIP, headerUA, incomingClaims, req, nil, nil)
	if err != nil {
		return SendResponse{}, err
	}

	switch item.kind {
	case itemError:
		if item.rawError == nil {
			return SendResponse{
				OK:       true,
				Deferred: "phase-7",
			}, nil
		}
		phase7 := s.getPhase7()
		if phase7 == nil {
			return SendResponse{
				OK:       true,
				Deferred: "phase-7",
			}, nil
		}
		issue, _, err := phase7.IngestError(ctx, *item.rawError)
		if err != nil {
			return SendResponse{}, err
		}
		return SendResponse{
			OK:      true,
			IssueID: issue.ID.String(),
		}, nil
	case itemIdentify:
		if err := s.ing.IngestIdentify(ctx, []store.IdentifyEnvelope{*item.identify}); err != nil {
			return SendResponse{}, err
		}
		return SendResponse{
			Cache:     item.cacheToken,
			SessionID: item.res.SessionID.String(),
			VisitID:   item.res.VisitID.String(),
		}, nil
	default:
		if err := s.ing.IngestEvents(ctx, []store.EventEnvelope{*item.event}); err != nil {
			return SendResponse{}, err
		}
		return SendResponse{
			Cache:     item.cacheToken,
			SessionID: item.res.SessionID.String(),
			VisitID:   item.res.VisitID.String(),
		}, nil
	}
}

// ProcessBatch validates and enriches up to 500 items, flushing events and
// identify records in single bulk calls to EventIngestor.
func (s *Ingestor) ProcessBatch(
	ctx context.Context,
	r *http.Request,
	headerIP string,
	headerUA string,
	incomingClaims *CacheClaims,
	items []CollectRequest,
) (BatchResponse, error) {
	resp := BatchResponse{
		Size:    len(items),
		Details: []BatchErrorDetail{},
	}
	if len(items) == 0 {
		return resp, nil
	}

	events := make([]store.EventEnvelope, 0, len(items))
	identifies := make([]store.IdentifyEnvelope, 0, 4)
	geoCache := make(map[geoCacheKey]detect.GeoInfo, 4)
	batchWebsites := make(map[uuid.UUID]error, 4)
	batchClaims := make(map[uuid.UUID]*CacheClaims, 4)
	totalProps := 0

	for i, req := range items {
		itemClaims := incomingClaims
		if itemClaims == nil {
			if siteID, err := uuid.Parse(strings.TrimSpace(req.Payload.Website)); err == nil {
				itemClaims = batchClaims[siteID]
			}
		}
		item, err := s.prepareItem(ctx, r, headerIP, headerUA, itemClaims, req, geoCache, batchWebsites)
		if err != nil {
			if errors.Is(err, ErrBotDetected) {
				continue
			}
			if !isItemValidationError(err) {
				return BatchResponse{}, err
			}
			resp.Errors++
			resp.Details = append(resp.Details, BatchErrorDetail{
				Index: i,
				Error: err.Error(),
			})
			continue
		}

		switch item.kind {
		case itemError:
			if item.rawError == nil {
				resp.Processed++
				continue
			}
			phase7 := s.getPhase7()
			if phase7 == nil {
				resp.Processed++
				continue
			}
			if _, _, err := phase7.IngestError(ctx, *item.rawError); err != nil {
				if errors.Is(err, domain.ErrRateLimited) {
					return BatchResponse{}, err
				}
				if !isItemValidationError(err) {
					return BatchResponse{}, err
				}
				resp.Errors++
				resp.Details = append(resp.Details, BatchErrorDetail{
					Index: i,
					Error: err.Error(),
				})
				continue
			}
			resp.Processed++
		case itemIdentify:
			if totalProps+len(item.identify.Properties) > maxBatchFlattenedProperties {
				return BatchResponse{}, fmt.Errorf("%w: batch properties exceed maximum of %d", domain.ErrValidation, maxBatchFlattenedProperties)
			}
			totalProps += len(item.identify.Properties)
			identifies = append(identifies, *item.identify)
			resp.Processed++
			if item.cacheToken != "" {
				resp.Cache = item.cacheToken
			}
			if siteID, err := uuid.Parse(item.res.Claims.WebsiteID); err == nil {
				c := item.res.Claims
				batchClaims[siteID] = &c
			}
		case itemEvent:
			if totalProps+len(item.event.Properties) > maxBatchFlattenedProperties {
				return BatchResponse{}, fmt.Errorf("%w: batch properties exceed maximum of %d", domain.ErrValidation, maxBatchFlattenedProperties)
			}
			totalProps += len(item.event.Properties)
			events = append(events, *item.event)
			resp.Processed++
			if item.cacheToken != "" {
				resp.Cache = item.cacheToken
			}
			if siteID, err := uuid.Parse(item.res.Claims.WebsiteID); err == nil && batchClaims[siteID] == nil {
				c := item.res.Claims
				batchClaims[siteID] = &c
			}
		}
	}

	if len(events) > 0 {
		if err := s.ing.IngestEvents(ctx, events); err != nil {
			return BatchResponse{}, err
		}
	}
	if len(identifies) > 0 {
		if err := s.ing.IngestIdentify(ctx, identifies); err != nil {
			return BatchResponse{}, err
		}
	}

	return resp, nil
}

func (s *Ingestor) prepareItem(
	ctx context.Context,
	r *http.Request,
	headerIP string,
	headerUA string,
	incomingClaims *CacheClaims,
	req CollectRequest,
	geoCache map[geoCacheKey]detect.GeoInfo,
	batchWebsites map[uuid.UUID]error,
) (preparedItem, error) {
	reqType := strings.ToLower(strings.TrimSpace(req.Type))
	switch reqType {
	case "error":
		if int64(len(req.Payload.Message)+len(req.Payload.Stack)+len(req.Payload.Breadcrumbs)+len(req.Payload.Context)) > maxErrorBodyBytes {
			return preparedItem{}, fmt.Errorf("%w: error payload too large", domain.ErrValidation)
		}
		if s.getPhase7() == nil {
			return preparedItem{kind: itemError}, nil
		}
	case "event", "identify", "performance":
	default:
		return preparedItem{}, ErrInvalidEventType
	}

	rawWebsite := strings.TrimSpace(req.Payload.Website)
	if rawWebsite == "" && r != nil {
		rawWebsite = strings.TrimSpace(r.Header.Get("x-fathom-website-id"))
	}
	websiteID, err := uuid.Parse(rawWebsite)
	if err != nil {
		return preparedItem{}, ErrInvalidWebsiteID
	}

	authorizedIdentity := s.isAuthorizedIdentity(ctx, r, websiteID)
	if !authorizedIdentity && reqType == "identify" {
		return preparedItem{}, ErrUnauthorizedIdentify
	}

	effectiveIP := headerIP
	trustCDN := s.det.IsTrustedProxy(r)
	effectiveUA := headerUA
	if authorizedIdentity {
		if overrideIP := strings.TrimSpace(req.Payload.IP); overrideIP != "" {
			effectiveIP = overrideIP
			trustCDN = false
			if s.det.IsBlockedIP(effectiveIP) || s.det.IsBlocked(effectiveIP) {
				return preparedItem{}, ErrBlockedClient
			}
		}
		if overrideUA := strings.TrimSpace(req.Payload.UserAgent); overrideUA != "" {
			effectiveUA = overrideUA
			if !s.cfg.DisableBotCheck && s.det.IsBot(effectiveUA) {
				return preparedItem{}, ErrBotDetected
			}
		}
	}

	var siteClaims *CacheClaims
	if incomingClaims != nil && incomingClaims.WebsiteID == websiteID.String() &&
		validateCacheBinding(*incomingClaims, effectiveIP, effectiveUA) {
		siteClaims = incomingClaims
	}

	if batchWebsites != nil {
		if cachedErr, seen := batchWebsites[websiteID]; seen {
			if cachedErr != nil {
				return preparedItem{}, cachedErr
			}
		} else {
			err := s.verifyWebsite(ctx, websiteID, siteClaims)
			batchWebsites[websiteID] = err
			if err != nil {
				return preparedItem{}, err
			}
		}
	} else if err := s.verifyWebsite(ctx, websiteID, siteClaims); err != nil {
		return preparedItem{}, err
	}

	createdAt, historical, err := parseTimestamp(req.Payload.Timestamp, s.now())
	if err != nil {
		return preparedItem{}, err
	}

	distinctID := ""
	if authorizedIdentity {
		distinctID = truncateRunes(strings.TrimSpace(req.Payload.ID), 50)
	}
	res, err := s.ResolveSession(ctx, websiteID, effectiveIP, effectiveUA, distinctID, req.Payload.Salt, createdAt, historical, siteClaims)
	if err != nil {
		return preparedItem{}, err
	}

	res.Claims.Aud = cacheTokenAudience
	res.Claims.Exp = s.now().Unix() + int64(cacheTokenTTL.Seconds())
	res.Claims.UAHash = computeUAHash(effectiveUA)
	res.Claims.IPPrefix = computeIPPrefix(effectiveIP)
	cacheToken, err := SignCacheToken(res.Claims, s.secretKey)
	if err != nil {
		return preparedItem{}, err
	}

	uaInfo := s.det.ParseUA(effectiveUA, req.Payload.Screen)
	geoInfo := s.lookupGeoCached(r, effectiveIP, trustCDN, geoCache)
	screen := truncateRunes(strings.TrimSpace(req.Payload.Screen), 11)
	language := truncateRunes(strings.TrimSpace(req.Payload.Language), 35)

	if reqType == "error" {
		parsedURL := ParseURLAndMarketing(req.Payload.URL, s.cfg.RemoveTrailingSlash)
		sid := res.SessionID
		vid := res.VisitID
		rawErr := service.RawErrorInput{
			WebsiteID:   websiteID,
			SessionID:   &sid,
			VisitID:     &vid,
			ClientIP:    effectiveIP,
			URLPath:     parsedURL.Path,
			Browser:     uaInfo.Browser,
			OS:          uaInfo.OS,
			Device:      uaInfo.Device,
			Country:     geoInfo.Country,
			ErrorType:   req.Payload.ErrorType,
			Message:     req.Payload.Message,
			Stack:       req.Payload.Stack,
			Release:     req.Payload.Release,
			Environment: req.Payload.Environment,
			Severity:    req.Payload.Severity,
			Breadcrumbs: req.Payload.Breadcrumbs,
			Context:     req.Payload.Context,
			Now:         createdAt,
		}
		return preparedItem{
			kind:       itemError,
			rawError:   &rawErr,
			res:        res,
			cacheToken: cacheToken,
		}, nil
	}

	if reqType == "identify" {
		props, err := FlattenProperties(req.Payload.Data)
		if err != nil {
			return preparedItem{}, err
		}
		env := store.IdentifyEnvelope{
			WebsiteID:  websiteID,
			SessionID:  res.SessionID,
			DistinctID: distinctID,
			Browser:    uaInfo.Browser,
			OS:         uaInfo.OS,
			Device:     uaInfo.Device,
			Screen:     screen,
			Language:   language,
			Country:    geoInfo.Country,
			Region:     geoInfo.Region,
			City:       geoInfo.City,
			Properties: props,
			CreatedAt:  createdAt,
		}
		return preparedItem{
			kind:       itemIdentify,
			identify:   &env,
			res:        res,
			cacheToken: cacheToken,
		}, nil
	}

	eventType := EventTypePageView
	if reqType == "performance" {
		eventType = EventTypePerformance
	} else if req.Payload.Name != "" {
		eventType = EventTypeCustom
	}

	eventName, err := SafeStringParam(req.Payload.Name, 50)
	if err != nil {
		return preparedItem{}, err
	}
	tag, err := SafeStringParam(req.Payload.Tag, 50)
	if err != nil {
		return preparedItem{}, err
	}

	parsedURL := ParseURLAndMarketing(req.Payload.URL, s.cfg.RemoveTrailingSlash)
	hostname := strings.TrimSpace(req.Payload.Hostname)
	if hostname == "" && r != nil {
		hostname = strings.TrimSpace(r.Header.Get("x-fathom-hostname"))
	}
	if hostname == "" {
		hostname = parsedURL.Hostname
	}
	hostname = truncateRunes(strings.ToLower(stripPort(hostname)), 100)

	parsedRef := ParseReferrer(req.Payload.Referrer, hostname)

	props, err := FlattenProperties(req.Payload.Data)
	if err != nil {
		return preparedItem{}, err
	}

	rev, err := ExtractRevenue(eventType, eventName, req.Payload.Data)
	if err != nil {
		return preparedItem{}, err
	}

	var lcp, inp, cls, fcp, ttfb *float64
	if eventType == EventTypePerformance {
		if lcp, err = sanitizeMetric(req.Payload.LCP, maxTimingMetric); err != nil {
			return preparedItem{}, err
		}
		if inp, err = sanitizeMetric(req.Payload.INP, maxTimingMetric); err != nil {
			return preparedItem{}, err
		}
		if cls, err = sanitizeMetric(req.Payload.CLS, maxCLSMetric); err != nil {
			return preparedItem{}, err
		}
		if fcp, err = sanitizeMetric(req.Payload.FCP, maxTimingMetric); err != nil {
			return preparedItem{}, err
		}
		if ttfb, err = sanitizeMetric(req.Payload.TTFB, maxTimingMetric); err != nil {
			return preparedItem{}, err
		}
	}

	ev := store.EventEnvelope{
		EventID:        uuid.New(),
		WebsiteID:      websiteID,
		SessionID:      res.SessionID,
		VisitID:        res.VisitID,
		EventType:      eventType,
		EventName:      eventName,
		URLPath:        parsedURL.Path,
		URLQuery:       parsedURL.Query,
		UTMSource:      parsedURL.UTMSource,
		UTMMedium:      parsedURL.UTMMedium,
		UTMCampaign:    parsedURL.UTMCampaign,
		UTMContent:     parsedURL.UTMContent,
		UTMTerm:        parsedURL.UTMTerm,
		ReferrerPath:   parsedRef.Path,
		ReferrerQuery:  parsedRef.Query,
		ReferrerDomain: parsedRef.Domain,
		PageTitle:      truncateRunes(req.Payload.Title, 500),
		GCLID:          parsedURL.GCLID,
		FBCLID:         parsedURL.FBCLID,
		MSCLKID:        parsedURL.MSCLKID,
		TTCLID:         parsedURL.TTCLID,
		LIFatID:        parsedURL.LIFatID,
		TWCLID:         parsedURL.TWCLID,
		Tag:            tag,
		Hostname:       hostname,
		LCP:            lcp,
		INP:            inp,
		CLS:            cls,
		FCP:            fcp,
		TTFB:           ttfb,
		Browser:        uaInfo.Browser,
		OS:             uaInfo.OS,
		Device:         uaInfo.Device,
		Screen:         screen,
		Language:       language,
		Country:        geoInfo.Country,
		Region:         geoInfo.Region,
		City:           geoInfo.City,
		DistinctID:     distinctID,
		Properties:     props,
		Revenue:        rev,
		CreatedAt:      createdAt,
	}

	return preparedItem{
		kind:       itemEvent,
		event:      &ev,
		res:        res,
		cacheToken: cacheToken,
	}, nil
}

func (s *Ingestor) lookupGeoCached(r *http.Request, ip string, trustCDN bool, cache map[geoCacheKey]detect.GeoInfo) detect.GeoInfo {
	if cache == nil {
		return s.det.LookupLocation(r, ip, trustCDN)
	}
	key := geoCacheKey{ip: ip, trustCDN: trustCDN}
	if info, ok := cache[key]; ok {
		return info
	}
	info := s.det.LookupLocation(r, ip, trustCDN)
	cache[key] = info
	return info
}

func sanitizeMetric(p *float64, maxVal float64) (*float64, error) {
	if p == nil {
		return nil, nil
	}
	v := *p
	if math.IsNaN(v) || math.IsInf(v, 0) || v < 0 || v >= maxVal {
		return nil, ErrInvalidNumber
	}
	return &v, nil
}

func parseTimestamp(raw any, fallback time.Time) (time.Time, bool, error) {
	if raw == nil {
		return fallback.UTC(), false, nil
	}
	switch v := raw.(type) {
	case float64:
		return unixNumberToTime(v, fallback)
	case int64:
		return unixNumberToTime(float64(v), fallback)
	case int:
		return unixNumberToTime(float64(v), fallback)
	case string:
		trimmed := strings.TrimSpace(v)
		if trimmed == "" {
			return fallback.UTC(), false, nil
		}
		for _, layout := range []string{time.RFC3339Nano, time.RFC3339} {
			if t, err := time.Parse(layout, trimmed); err == nil {
				return t.UTC(), true, nil
			}
		}
		if f, err := strconv.ParseFloat(trimmed, 64); err == nil {
			return unixNumberToTime(f, fallback)
		}
		return time.Time{}, false, fmt.Errorf("%w: %q", ErrInvalidTimestamp, trimmed)
	default:
		return time.Time{}, false, ErrInvalidTimestamp
	}
}

func unixNumberToTime(num float64, fallback time.Time) (time.Time, bool, error) {
	if math.IsNaN(num) || math.IsInf(num, 0) || num < 0 {
		return time.Time{}, false, ErrInvalidTimestamp
	}
	if num == 0 {
		return fallback.UTC(), false, nil
	}
	if num >= 1e12 {
		return time.UnixMilli(int64(num)).UTC(), true, nil
	}
	sec := int64(num)
	nsec := int64((num - float64(sec)) * 1e9)
	return time.Unix(sec, nsec).UTC(), true, nil
}

func isItemValidationError(err error) bool {
	return errors.Is(err, ErrWebsiteNotFound) ||
		errors.Is(err, domain.ErrNotFound) ||
		errors.Is(err, domain.ErrValidation) ||
		errors.Is(err, ErrInvalidWebsiteID) ||
		errors.Is(err, ErrInvalidEventType) ||
		errors.Is(err, ErrInvalidTimestamp) ||
		errors.Is(err, ErrBlockedClient) ||
		errors.Is(err, ErrMaxDepthExceeded) ||
		errors.Is(err, ErrInvalidNumber) ||
		errors.Is(err, ErrInvalidRevenue) ||
		errors.Is(err, ErrUnsafeStringParam)
}
