package service

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/crueber/fathom/internal/domain"
	"github.com/crueber/fathom/internal/store"
	"github.com/google/uuid"
)

var (
	_ store.MetadataStore            = (*MemStore)(nil)
	_ store.EventIngestor            = (*MemStore)(nil)
	_ store.AnalyticsStore           = (*MemStore)(nil)
	_ store.EventSessionStore        = (*MemStore)(nil)
	_ store.ReportStore              = (*MemStore)(nil)
	_ store.LinkPixelBoardShareStore = (*MemStore)(nil)
	_ store.ReplayErrorStore         = (*MemStore)(nil)
)

type memSessionProp struct {
	store.DataProperty
	WebsiteID  uuid.UUID
	DistinctID string
	CreatedAt  time.Time
}

// MemSession stores an analytical session row recorded by MemStore.
type MemSession struct {
	SessionID  uuid.UUID
	WebsiteID  uuid.UUID
	Browser    string
	OS         string
	Device     string
	Screen     string
	Language   string
	Country    string
	Region     string
	City       string
	DistinctID string
	CreatedAt  time.Time
}

// MemSessionLink stores a session_links row recorded by MemStore.
type MemSessionLink struct {
	WebsiteID  uuid.UUID
	SessionID  uuid.UUID
	DistinctID string
	CreatedAt  time.Time
}

// MemRevenue stores a revenues row recorded by MemStore.
type MemRevenue struct {
	RevenueID uuid.UUID
	WebsiteID uuid.UUID
	SessionID uuid.UUID
	EventID   uuid.UUID
	EventName string
	Currency  string
	Amount    float64
	CreatedAt time.Time
}

// MemStore is an in-memory implementation of store.MetadataStore and store.EventIngestor
// for fast unit and HTTP tests.
type MemStore struct {
	mu                sync.RWMutex
	appSettings       map[string]string
	users             map[uuid.UUID]domain.User
	sessions          map[uuid.UUID]domain.Session
	apiKeys           map[uuid.UUID]domain.APIKey
	teams             map[uuid.UUID]domain.Team
	teamMembers       map[uuid.UUID]map[uuid.UUID]domain.TeamMember // teamID -> userID -> member
	websites          map[uuid.UUID]domain.Website
	pins              map[uuid.UUID]map[uuid.UUID]time.Time // userID -> websiteID -> pinnedAt
	segments          map[uuid.UUID]domain.Segment
	cohorts           map[uuid.UUID]domain.Cohort
	annotations       map[uuid.UUID]domain.Annotation
	funnels           map[uuid.UUID]domain.Funnel
	goals             map[uuid.UUID]domain.Goal
	analyticsSessions map[uuid.UUID]MemSession
	events            []store.EventEnvelope
	identifies        []store.IdentifyEnvelope
	sessionLinks      map[uuid.UUID]map[uuid.UUID]map[string]time.Time // websiteID -> sessionID -> distinctID -> createdAt
	sessionData       map[uuid.UUID]map[string]memSessionProp          // sessionID -> dataKey -> prop
	eventData         map[uuid.UUID][]store.DataProperty               // eventID -> props
	revenues          []MemRevenue
	links             map[uuid.UUID]domain.Link
	pixels            map[uuid.UUID]domain.Pixel
	linkEvents        []domain.EntityHitEnvelope
	pixelEvents       []domain.EntityHitEnvelope
	boards            map[uuid.UUID]domain.Board
	shares            map[uuid.UUID]domain.Share
	replayChunks      map[memReplayChunkKey]domain.ReplayChunkInput
	savedReplays      map[memReplayVisitKey]domain.SavedReplay
	heatmapEvents     []domain.HeatmapEventInput
	errorIssues       map[uuid.UUID]domain.ErrorIssue
	errorIssueByFP    map[uuid.UUID]map[string]uuid.UUID // websiteID -> fingerprint -> issueID
	errorEvents       []domain.ErrorEvent
	errorRateLimits   map[memErrorRateKey]int
}

// NewMemStore creates an initialized empty in-memory MetadataStore and EventIngestor.
func NewMemStore() *MemStore {
	return &MemStore{
		appSettings:       make(map[string]string),
		users:             make(map[uuid.UUID]domain.User),
		sessions:          make(map[uuid.UUID]domain.Session),
		apiKeys:           make(map[uuid.UUID]domain.APIKey),
		teams:             make(map[uuid.UUID]domain.Team),
		teamMembers:       make(map[uuid.UUID]map[uuid.UUID]domain.TeamMember),
		websites:          make(map[uuid.UUID]domain.Website),
		pins:              make(map[uuid.UUID]map[uuid.UUID]time.Time),
		segments:          make(map[uuid.UUID]domain.Segment),
		cohorts:           make(map[uuid.UUID]domain.Cohort),
		annotations:       make(map[uuid.UUID]domain.Annotation),
		funnels:           make(map[uuid.UUID]domain.Funnel),
		goals:             make(map[uuid.UUID]domain.Goal),
		analyticsSessions: make(map[uuid.UUID]MemSession),
		sessionLinks:      make(map[uuid.UUID]map[uuid.UUID]map[string]time.Time),
		sessionData:       make(map[uuid.UUID]map[string]memSessionProp),
		eventData:         make(map[uuid.UUID][]store.DataProperty),
		links:             make(map[uuid.UUID]domain.Link),
		pixels:            make(map[uuid.UUID]domain.Pixel),
		boards:            make(map[uuid.UUID]domain.Board),
		shares:            make(map[uuid.UUID]domain.Share),
		replayChunks:      make(map[memReplayChunkKey]domain.ReplayChunkInput),
		savedReplays:      make(map[memReplayVisitKey]domain.SavedReplay),
		errorIssues:       make(map[uuid.UUID]domain.ErrorIssue),
		errorIssueByFP:    make(map[uuid.UUID]map[string]uuid.UUID),
		errorRateLimits:   make(map[memErrorRateKey]int),
	}
}

func (m *MemStore) Ping(context.Context) error { return nil }

func (m *MemStore) GetAppSetting(_ context.Context, key string) (string, bool, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	v, ok := m.appSettings[key]
	return v, ok, nil
}

func (m *MemStore) SetAppSetting(_ context.Context, key, value string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.appSettings[key] = value
	return nil
}

func (m *MemStore) SetAppSettings(_ context.Context, settings map[string]string) error {
	if len(settings) == 0 {
		return nil
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	for k, v := range settings {
		m.appSettings[k] = v
	}
	return nil
}

func (m *MemStore) GetAppSettingsByPrefix(_ context.Context, prefix string) (map[string]string, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := make(map[string]string)
	for k, v := range m.appSettings {
		if strings.HasPrefix(k, prefix) {
			out[k] = v
		}
	}
	return out, nil
}

func cloneUser(u domain.User) domain.User {
	u.OIDCGroups = slices.Clone(u.OIDCGroups)
	if u.LastLoginAt != nil {
		t := *u.LastLoginAt
		u.LastLoginAt = &t
	}
	return u
}

func cloneAPIKey(k domain.APIKey) domain.APIKey {
	if k.LastUsedAt != nil {
		t := *k.LastUsedAt
		k.LastUsedAt = &t
	}
	if k.ExpiresAt != nil {
		t := *k.ExpiresAt
		k.ExpiresAt = &t
	}
	return k
}

func cloneWebsite(w domain.Website) domain.Website {
	if w.UserID != nil {
		id := *w.UserID
		w.UserID = &id
	}
	if w.TeamID != nil {
		id := *w.TeamID
		w.TeamID = &id
	}
	if w.ResetAt != nil {
		t := *w.ResetAt
		w.ResetAt = &t
	}
	return w
}

func (m *MemStore) CountUsers(context.Context) (int64, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return int64(len(m.users)), nil
}

func (m *MemStore) CreateUser(_ context.Context, user domain.User) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, existing := range m.users {
		if existing.Username == user.Username {
			return domain.ErrConflict
		}
		if existing.OIDCIssuer == user.OIDCIssuer && existing.OIDCSubject == user.OIDCSubject {
			return domain.ErrConflict
		}
	}
	m.users[user.ID] = cloneUser(user)
	return nil
}

func (m *MemStore) GetUserByID(_ context.Context, id uuid.UUID) (domain.User, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	u, ok := m.users[id]
	if !ok {
		return domain.User{}, domain.ErrNotFound
	}
	return cloneUser(u), nil
}

func (m *MemStore) GetUserByOIDC(_ context.Context, issuer, subject string) (domain.User, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	for _, u := range m.users {
		if u.OIDCIssuer == issuer && u.OIDCSubject == subject {
			return cloneUser(u), nil
		}
	}
	return domain.User{}, domain.ErrNotFound
}

func (m *MemStore) GetUserByUsername(_ context.Context, username string) (domain.User, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	for _, u := range m.users {
		if u.Username == username {
			return cloneUser(u), nil
		}
	}
	return domain.User{}, domain.ErrNotFound
}

func (m *MemStore) ListUsers(context.Context) ([]domain.User, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := make([]domain.User, 0, len(m.users))
	for _, u := range m.users {
		out = append(out, cloneUser(u))
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].CreatedAt.Equal(out[j].CreatedAt) {
			return out[i].ID.String() < out[j].ID.String()
		}
		return out[i].CreatedAt.Before(out[j].CreatedAt)
	})
	return out, nil
}

func (m *MemStore) SearchUsersForTeam(_ context.Context, teamID uuid.UUID, query string, limit int) ([]domain.User, error) {
	if limit <= 0 {
		limit = 10
	} else if limit > 20 {
		limit = 20
	}
	trimmed := strings.TrimSpace(query)
	lowerQ := strings.ToLower(trimmed)

	m.mu.RLock()
	defer m.mu.RUnlock()

	members := m.teamMembers[teamID]
	type rankedUser struct {
		user domain.User
		rank int
		key  string
	}
	var ranked []rankedUser
	for _, u := range m.users {
		if !u.IsActive {
			continue
		}
		if members != nil {
			if _, exists := members[u.ID]; exists {
				continue
			}
		}
		lowerName := strings.ToLower(u.DisplayName)
		lowerUser := strings.ToLower(u.Username)
		lowerEmail := strings.ToLower(u.Email)

		rank := 2
		if lowerQ != "" {
			if !strings.Contains(lowerName, lowerQ) &&
				!strings.Contains(lowerUser, lowerQ) &&
				!strings.Contains(lowerEmail, lowerQ) {
				continue
			}
			switch {
			case lowerEmail == lowerQ || lowerUser == lowerQ:
				rank = 0
			case strings.HasPrefix(lowerName, lowerQ) ||
				strings.HasPrefix(lowerUser, lowerQ) ||
				strings.HasPrefix(lowerEmail, lowerQ):
				rank = 1
			}
		}

		sortKey := lowerName
		if sortKey == "" {
			sortKey = lowerUser
		}
		ranked = append(ranked, rankedUser{
			user: cloneUser(u),
			rank: rank,
			key:  sortKey,
		})
	}

	sort.Slice(ranked, func(i, j int) bool {
		if ranked[i].rank != ranked[j].rank {
			return ranked[i].rank < ranked[j].rank
		}
		if ranked[i].key != ranked[j].key {
			return ranked[i].key < ranked[j].key
		}
		return ranked[i].user.Username < ranked[j].user.Username
	})

	if len(ranked) > limit {
		ranked = ranked[:limit]
	}
	out := make([]domain.User, len(ranked))
	for i, item := range ranked {
		out[i] = item.user
	}
	return out, nil
}

func (m *MemStore) UpdateUserLogin(_ context.Context, user domain.User) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	existing, ok := m.users[user.ID]
	if !ok {
		return domain.ErrNotFound
	}
	for id, other := range m.users {
		if id != user.ID && other.Username == user.Username {
			return domain.ErrConflict
		}
	}
	existing.Username = user.Username
	existing.Email = user.Email
	existing.DisplayName = user.DisplayName
	existing.Role = user.Role
	existing.OIDCGroups = slices.Clone(user.OIDCGroups)
	if user.LastLoginAt != nil {
		t := *user.LastLoginAt
		existing.LastLoginAt = &t
	} else {
		existing.LastLoginAt = nil
	}
	existing.UpdatedAt = user.UpdatedAt
	m.users[user.ID] = existing
	return nil
}

func (m *MemStore) UpdateUserProfile(_ context.Context, id uuid.UUID, displayName, locale, theme string, updatedAt time.Time) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	u, ok := m.users[id]
	if !ok {
		return domain.ErrNotFound
	}
	u.DisplayName = displayName
	u.Locale = locale
	u.Theme = theme
	u.UpdatedAt = updatedAt
	m.users[id] = u
	return nil
}

func (m *MemStore) UpdateUserActive(_ context.Context, id uuid.UUID, active bool, updatedAt time.Time) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	u, ok := m.users[id]
	if !ok {
		return domain.ErrNotFound
	}
	u.IsActive = active
	u.UpdatedAt = updatedAt
	m.users[id] = u
	return nil
}

func (m *MemStore) DeleteUser(_ context.Context, id uuid.UUID) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.users[id]; !ok {
		return domain.ErrNotFound
	}
	delete(m.users, id)
	for sid, sess := range m.sessions {
		if sess.UserID == id {
			delete(m.sessions, sid)
		}
	}
	for kid, key := range m.apiKeys {
		if key.UserID == id {
			delete(m.apiKeys, kid)
		}
	}
	for _, members := range m.teamMembers {
		delete(members, id)
	}
	for wid, w := range m.websites {
		if w.UserID != nil && *w.UserID == id {
			delete(m.websites, wid)
			for _, userPins := range m.pins {
				delete(userPins, wid)
			}
			m.clearWebsiteAnalyticsLocked(wid)
			m.clearWebsiteConfigLocked(wid)
			m.deleteSharesByEntityLocked(domain.ShareEntityWebsite, wid)
		}
	}
	for lid, l := range m.links {
		if l.UserID != nil && *l.UserID == id {
			m.deleteLinkLocked(lid)
		}
	}
	for pid, px := range m.pixels {
		if px.UserID != nil && *px.UserID == id {
			m.deletePixelLocked(pid)
		}
	}
	for bid, b := range m.boards {
		if b.UserID != nil && *b.UserID == id {
			m.deleteBoardLocked(bid)
		}
	}
	for k, sv := range m.savedReplays {
		if sv.UserID != nil && *sv.UserID == id {
			sv.UserID = nil
			m.savedReplays[k] = sv
		}
	}
	for issueID, issue := range m.errorIssues {
		if issue.ResolvedBy != nil && *issue.ResolvedBy == id {
			issue.ResolvedBy = nil
			m.errorIssues[issueID] = issue
		}
	}
	for sid, sh := range m.shares {
		if sh.CreatedBy != nil && *sh.CreatedBy == id {
			sh.CreatedBy = nil
			m.shares[sid] = sh
		}
	}
	delete(m.pins, id)
	return nil
}

func (m *MemStore) CreateSession(_ context.Context, sess domain.Session) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, existing := range m.sessions {
		if existing.TokenHash == sess.TokenHash {
			return domain.ErrConflict
		}
	}
	m.sessions[sess.ID] = sess
	return nil
}

func (m *MemStore) GetSessionByTokenHash(_ context.Context, tokenHash string) (domain.Session, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	for _, sess := range m.sessions {
		if sess.TokenHash == tokenHash {
			return sess, nil
		}
	}
	return domain.Session{}, domain.ErrNotFound
}

func (m *MemStore) TouchSession(_ context.Context, id uuid.UUID, lastSeen time.Time) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	sess, ok := m.sessions[id]
	if !ok {
		return nil
	}
	sess.LastSeenAt = lastSeen
	m.sessions[id] = sess
	return nil
}

func (m *MemStore) DeleteSession(_ context.Context, id uuid.UUID) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.sessions, id)
	return nil
}

func (m *MemStore) DeleteUserSessions(_ context.Context, userID uuid.UUID) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	for sid, sess := range m.sessions {
		if sess.UserID == userID {
			delete(m.sessions, sid)
		}
	}
	return nil
}

func (m *MemStore) CreateAPIKey(_ context.Context, key domain.APIKey) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, existing := range m.apiKeys {
		if existing.KeyHash == key.KeyHash {
			return domain.ErrConflict
		}
	}
	m.apiKeys[key.ID] = cloneAPIKey(key)
	return nil
}

func (m *MemStore) GetAPIKeyByHash(_ context.Context, keyHash string) (domain.APIKey, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	for _, key := range m.apiKeys {
		if key.KeyHash == keyHash {
			return cloneAPIKey(key), nil
		}
	}
	return domain.APIKey{}, domain.ErrNotFound
}

func (m *MemStore) ListAPIKeysByUser(_ context.Context, userID uuid.UUID) ([]domain.APIKey, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	var out []domain.APIKey
	for _, key := range m.apiKeys {
		if key.UserID == userID {
			out = append(out, cloneAPIKey(key))
		}
	}
	sort.Slice(out, func(i, j int) bool {
		return out[i].CreatedAt.After(out[j].CreatedAt)
	})
	return out, nil
}

func (m *MemStore) TouchAPIKey(_ context.Context, id uuid.UUID, usedAt time.Time) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	key, ok := m.apiKeys[id]
	if !ok {
		return nil
	}
	t := usedAt
	key.LastUsedAt = &t
	m.apiKeys[id] = key
	return nil
}

func (m *MemStore) DeleteAPIKey(_ context.Context, id, userID uuid.UUID) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	key, ok := m.apiKeys[id]
	if !ok || key.UserID != userID {
		return domain.ErrNotFound
	}
	delete(m.apiKeys, id)
	return nil
}

func (m *MemStore) CreateTeam(_ context.Context, team domain.Team, ownerID, memberID uuid.UUID, memberSource string, now time.Time) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if memberSource == "" {
		memberSource = "local"
	}
	for _, existing := range m.teams {
		if existing.AccessCode == team.AccessCode {
			return domain.ErrConflict
		}
		if team.OIDCGroup != "" && existing.OIDCGroup == team.OIDCGroup {
			return domain.ErrConflict
		}
	}
	m.teams[team.ID] = team
	if m.teamMembers[team.ID] == nil {
		m.teamMembers[team.ID] = make(map[uuid.UUID]domain.TeamMember)
	}
	m.teamMembers[team.ID][ownerID] = domain.TeamMember{
		ID:        memberID,
		TeamID:    team.ID,
		UserID:    ownerID,
		Role:      domain.TeamRoleOwner,
		Source:    memberSource,
		CreatedAt: now,
		UpdatedAt: now,
	}
	return nil
}

func (m *MemStore) EnsureOIDCTeam(_ context.Context, team domain.Team) (domain.Team, error) {
	if strings.TrimSpace(team.OIDCGroup) == "" {
		return domain.Team{}, fmt.Errorf("%w: oidc_group is required", domain.ErrValidation)
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	for id, existing := range m.teams {
		if existing.OIDCGroup == team.OIDCGroup {
			existing.Name = team.Name
			existing.UpdatedAt = team.UpdatedAt
			m.teams[id] = existing
			return existing, nil
		}
	}
	for _, existing := range m.teams {
		if existing.AccessCode == team.AccessCode {
			return domain.Team{}, domain.ErrConflict
		}
	}
	m.teams[team.ID] = team
	return team, nil
}

func (m *MemStore) GetTeamByID(_ context.Context, id uuid.UUID) (domain.Team, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	t, ok := m.teams[id]
	if !ok {
		return domain.Team{}, domain.ErrNotFound
	}
	return t, nil
}

func (m *MemStore) GetTeamByAccessCode(_ context.Context, accessCode string) (domain.Team, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	for _, t := range m.teams {
		if t.AccessCode == accessCode {
			return t, nil
		}
	}
	return domain.Team{}, domain.ErrNotFound
}

func (m *MemStore) GetTeamByOIDCGroup(_ context.Context, oidcGroup string) (domain.Team, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	for _, t := range m.teams {
		if t.OIDCGroup == oidcGroup {
			return t, nil
		}
	}
	return domain.Team{}, domain.ErrNotFound
}

func (m *MemStore) teamWebsiteCountLocked(teamID uuid.UUID) int {
	n := 0
	for _, w := range m.websites {
		if w.TeamID != nil && *w.TeamID == teamID {
			n++
		}
	}
	return n
}

func (m *MemStore) ListAllTeams(context.Context) ([]domain.TeamWithRole, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := make([]domain.TeamWithRole, 0, len(m.teams))
	for _, t := range m.teams {
		source := "local"
		if t.OIDCGroup != "" {
			source = "oidc"
		}
		out = append(out, domain.TeamWithRole{
			Team:         t,
			Role:         domain.TeamRoleOwner,
			Source:       source,
			MemberCount:  len(m.teamMembers[t.ID]),
			WebsiteCount: m.teamWebsiteCountLocked(t.ID),
		})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Team.CreatedAt.Equal(out[j].Team.CreatedAt) {
			return out[i].Team.ID.String() < out[j].Team.ID.String()
		}
		return out[i].Team.CreatedAt.Before(out[j].Team.CreatedAt)
	})
	return out, nil
}

func (m *MemStore) ListTeamsByUser(_ context.Context, userID uuid.UUID) ([]domain.TeamWithRole, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	var out []domain.TeamWithRole
	for teamID, members := range m.teamMembers {
		mem, ok := members[userID]
		if !ok {
			continue
		}
		t, ok := m.teams[teamID]
		if !ok {
			continue
		}
		out = append(out, domain.TeamWithRole{
			Team:         t,
			Role:         mem.Role,
			Source:       mem.Source,
			MemberCount:  len(members),
			WebsiteCount: m.teamWebsiteCountLocked(teamID),
		})
	}
	sort.Slice(out, func(i, j int) bool {
		return out[i].Team.Name < out[j].Team.Name
	})
	return out, nil
}

func (m *MemStore) UpdateTeam(_ context.Context, id uuid.UUID, name, accessCode string, updatedAt time.Time) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	t, ok := m.teams[id]
	if !ok {
		return domain.ErrNotFound
	}
	for otherID, other := range m.teams {
		if otherID != id && other.AccessCode == accessCode {
			return domain.ErrConflict
		}
	}
	t.Name = name
	t.AccessCode = accessCode
	t.UpdatedAt = updatedAt
	m.teams[id] = t
	return nil
}

func (m *MemStore) DeleteTeam(_ context.Context, id uuid.UUID) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.teams[id]; !ok {
		return domain.ErrNotFound
	}
	delete(m.teams, id)
	delete(m.teamMembers, id)
	for wid, w := range m.websites {
		if w.TeamID != nil && *w.TeamID == id {
			delete(m.websites, wid)
			for _, userPins := range m.pins {
				delete(userPins, wid)
			}
			m.clearWebsiteAnalyticsLocked(wid)
			m.clearWebsiteConfigLocked(wid)
			m.deleteSharesByEntityLocked(domain.ShareEntityWebsite, wid)
		}
	}
	for lid, l := range m.links {
		if l.TeamID != nil && *l.TeamID == id {
			m.deleteLinkLocked(lid)
		}
	}
	for pid, px := range m.pixels {
		if px.TeamID != nil && *px.TeamID == id {
			m.deletePixelLocked(pid)
		}
	}
	for bid, b := range m.boards {
		if b.TeamID != nil && *b.TeamID == id {
			m.deleteBoardLocked(bid)
		}
	}
	return nil
}

func (m *MemStore) enrichTeamMemberLocked(mem domain.TeamMember) domain.TeamMember {
	if u, ok := m.users[mem.UserID]; ok {
		mem.Username = u.Username
		mem.Email = u.Email
		mem.DisplayName = u.DisplayName
	}
	return mem
}

func (m *MemStore) GetTeamMember(_ context.Context, teamID, userID uuid.UUID) (domain.TeamMember, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	members := m.teamMembers[teamID]
	if members == nil {
		return domain.TeamMember{}, domain.ErrNotFound
	}
	mem, ok := members[userID]
	if !ok {
		return domain.TeamMember{}, domain.ErrNotFound
	}
	return m.enrichTeamMemberLocked(mem), nil
}

func (m *MemStore) ListTeamMembers(_ context.Context, teamID uuid.UUID) ([]domain.TeamMember, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	members := m.teamMembers[teamID]
	out := make([]domain.TeamMember, 0, len(members))
	for _, mem := range members {
		out = append(out, m.enrichTeamMemberLocked(mem))
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].CreatedAt.Equal(out[j].CreatedAt) {
			return out[i].ID.String() < out[j].ID.String()
		}
		return out[i].CreatedAt.Before(out[j].CreatedAt)
	})
	return out, nil
}

func (m *MemStore) CreateTeamMember(_ context.Context, member domain.TeamMember) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.teams[member.TeamID]; !ok {
		return domain.ErrNotFound
	}
	if _, ok := m.users[member.UserID]; !ok {
		return domain.ErrNotFound
	}
	if member.Source == "" {
		member.Source = "local"
	}
	if m.teamMembers[member.TeamID] == nil {
		m.teamMembers[member.TeamID] = make(map[uuid.UUID]domain.TeamMember)
	}
	if _, exists := m.teamMembers[member.TeamID][member.UserID]; exists {
		return domain.ErrConflict
	}
	m.teamMembers[member.TeamID][member.UserID] = member
	return nil
}

func (m *MemStore) UpsertTeamMember(_ context.Context, member domain.TeamMember) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.teams[member.TeamID]; !ok {
		return domain.ErrNotFound
	}
	if _, ok := m.users[member.UserID]; !ok {
		return domain.ErrNotFound
	}
	if member.Source == "" {
		member.Source = "local"
	}
	if m.teamMembers[member.TeamID] == nil {
		m.teamMembers[member.TeamID] = make(map[uuid.UUID]domain.TeamMember)
	}
	if existing, ok := m.teamMembers[member.TeamID][member.UserID]; ok {
		existing.Role = member.Role
		existing.Source = member.Source
		existing.UpdatedAt = member.UpdatedAt
		m.teamMembers[member.TeamID][member.UserID] = existing
		return nil
	}
	m.teamMembers[member.TeamID][member.UserID] = member
	return nil
}

func (m *MemStore) hasOtherActiveTeamOwnerLocked(teamID, excludeUserID uuid.UUID) bool {
	members := m.teamMembers[teamID]
	for uid, mem := range members {
		if uid == excludeUserID || mem.Role != domain.TeamRoleOwner {
			continue
		}
		if u, ok := m.users[uid]; ok && u.IsActive {
			return true
		}
	}
	return false
}

func (m *MemStore) UpdateTeamMemberRole(_ context.Context, teamID, userID uuid.UUID, role domain.TeamRole, updatedAt time.Time) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.teams[teamID]; !ok {
		return domain.ErrNotFound
	}
	members := m.teamMembers[teamID]
	if members == nil {
		return domain.ErrNotFound
	}
	mem, ok := members[userID]
	if !ok {
		return domain.ErrNotFound
	}
	if mem.Role == domain.TeamRoleOwner && role != domain.TeamRoleOwner && !m.hasOtherActiveTeamOwnerLocked(teamID, userID) {
		return fmt.Errorf("%w: cannot remove or demote the last team owner", domain.ErrConflict)
	}
	mem.Role = role
	mem.UpdatedAt = updatedAt
	members[userID] = mem
	return nil
}

func (m *MemStore) DeleteTeamMember(_ context.Context, teamID, userID uuid.UUID) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.teams[teamID]; !ok {
		return domain.ErrNotFound
	}
	members := m.teamMembers[teamID]
	if members == nil {
		return domain.ErrNotFound
	}
	mem, ok := members[userID]
	if !ok {
		return domain.ErrNotFound
	}
	if mem.Role == domain.TeamRoleOwner && !m.hasOtherActiveTeamOwnerLocked(teamID, userID) {
		return fmt.Errorf("%w: cannot remove or demote the last team owner", domain.ErrConflict)
	}
	delete(members, userID)
	return nil
}

func (m *MemStore) SyncUserOIDCTeams(_ context.Context, userID uuid.UUID, desiredTeamIDs []uuid.UUID, now time.Time) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	role := domain.TeamRoleMember
	if u, ok := m.users[userID]; ok && u.Role == domain.RoleViewOnly {
		role = domain.TeamRoleViewOnly
	}

	desired := make(map[uuid.UUID]struct{}, len(desiredTeamIDs))
	for _, tid := range desiredTeamIDs {
		desired[tid] = struct{}{}
	}

	for teamID, members := range m.teamMembers {
		mem, ok := members[userID]
		if !ok || mem.Source != "oidc" {
			continue
		}
		if _, keep := desired[teamID]; !keep {
			delete(members, userID)
		}
	}

	for _, tid := range desiredTeamIDs {
		if _, ok := m.teams[tid]; !ok {
			continue
		}
		if m.teamMembers[tid] == nil {
			m.teamMembers[tid] = make(map[uuid.UUID]domain.TeamMember)
		}
		if existing, exists := m.teamMembers[tid][userID]; exists {
			if existing.Source == "oidc" {
				existing.Role = role
				existing.UpdatedAt = now
				m.teamMembers[tid][userID] = existing
			}
			continue
		}
		m.teamMembers[tid][userID] = domain.TeamMember{
			ID:        uuid.New(),
			TeamID:    tid,
			UserID:    userID,
			Role:      role,
			Source:    "oidc",
			CreatedAt: now,
			UpdatedAt: now,
		}
	}
	return nil
}

func (m *MemStore) CreateWebsite(_ context.Context, website domain.Website) error {
	if website.ReplayConfig == (domain.ReplayConfig{}) {
		website.ReplayConfig = domain.DefaultReplayConfig()
	} else {
		if err := website.ReplayConfig.Validate(); err != nil {
			return err
		}
		website.ReplayConfig = website.ReplayConfig.Normalize()
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if (website.UserID != nil) == (website.TeamID != nil) {
		return domain.ErrValidation
	}
	m.websites[website.ID] = cloneWebsite(website)
	return nil
}

func (m *MemStore) GetWebsiteByID(_ context.Context, id uuid.UUID) (domain.Website, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	w, ok := m.websites[id]
	if !ok {
		return domain.Website{}, domain.ErrNotFound
	}
	return cloneWebsite(w), nil
}

func (m *MemStore) ListAllWebsites(context.Context) ([]domain.Website, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := make([]domain.Website, 0, len(m.websites))
	for _, w := range m.websites {
		out = append(out, cloneWebsite(w))
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].CreatedAt.Equal(out[j].CreatedAt) {
			return out[i].ID.String() < out[j].ID.String()
		}
		return out[i].CreatedAt.Before(out[j].CreatedAt)
	})
	return out, nil
}

func (m *MemStore) ListAccessibleWebsites(_ context.Context, userID uuid.UUID, isAdmin bool) ([]domain.AccessibleWebsite, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	userPins := m.pins[userID]
	var out []domain.AccessibleWebsite

	for _, w := range m.websites {
		var item domain.AccessibleWebsite
		item.Website = cloneWebsite(w)
		if userPins != nil {
			_, item.Pinned = userPins[w.ID]
		}

		if w.TeamID != nil {
			var mem domain.TeamMember
			var isMember bool
			if members := m.teamMembers[*w.TeamID]; members != nil {
				mem, isMember = members[userID]
			}
			if !isAdmin && !isMember {
				continue
			}
			item.WorkspaceType = "team"
			if t, ok := m.teams[*w.TeamID]; ok {
				item.TeamName = t.Name
			}
			if isMember {
				item.EffectiveRole = string(mem.Role)
				item.CanManage = isAdmin || mem.Role == domain.TeamRoleOwner || mem.Role == domain.TeamRoleManager
			} else {
				item.EffectiveRole = string(domain.RoleAdmin)
				item.CanManage = true
			}
		} else {
			isOwner := w.UserID != nil && *w.UserID == userID
			if !isAdmin && !isOwner {
				continue
			}
			item.WorkspaceType = "personal"
			if isOwner {
				item.EffectiveRole = "owner"
				item.CanManage = true
			} else {
				item.EffectiveRole = string(domain.RoleAdmin)
				item.CanManage = true
			}
		}
		out = append(out, item)
	}

	sort.Slice(out, func(i, j int) bool {
		if out[i].Pinned != out[j].Pinned {
			return out[i].Pinned
		}
		iTeam := out[i].Website.TeamID != nil
		jTeam := out[j].Website.TeamID != nil
		if iTeam != jTeam {
			return !iTeam
		}
		return out[i].Website.Name < out[j].Website.Name
	})
	return out, nil
}

func (m *MemStore) ListWebsitesByTeam(_ context.Context, teamID uuid.UUID) ([]domain.Website, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	var out []domain.Website
	for _, w := range m.websites {
		if w.TeamID != nil && *w.TeamID == teamID {
			out = append(out, cloneWebsite(w))
		}
	}
	sort.Slice(out, func(i, j int) bool {
		return out[i].Name < out[j].Name
	})
	return out, nil
}

func (m *MemStore) UpdateWebsite(_ context.Context, id uuid.UUID, name, domainName string, updatedAt time.Time) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	w, ok := m.websites[id]
	if !ok {
		return domain.ErrNotFound
	}
	w.Name = name
	w.Domain = domainName
	w.UpdatedAt = updatedAt
	m.websites[id] = w
	return nil
}

func (m *MemStore) ResetWebsite(_ context.Context, id uuid.UUID, resetAt time.Time) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	w, ok := m.websites[id]
	if !ok {
		return domain.ErrNotFound
	}
	t := resetAt
	w.ResetAt = &t
	w.UpdatedAt = resetAt
	m.websites[id] = w
	return nil
}

func (m *MemStore) TransferWebsite(_ context.Context, id uuid.UUID, newUserID, newTeamID *uuid.UUID, updatedAt time.Time) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if (newUserID != nil) == (newTeamID != nil) {
		return domain.ErrValidation
	}
	w, ok := m.websites[id]
	if !ok {
		return domain.ErrNotFound
	}
	if newUserID != nil {
		if _, exists := m.users[*newUserID]; !exists {
			return domain.ErrValidation
		}
		uid := *newUserID
		w.UserID = &uid
		w.TeamID = nil
	} else {
		if _, exists := m.teams[*newTeamID]; !exists {
			return domain.ErrValidation
		}
		tid := *newTeamID
		w.TeamID = &tid
		w.UserID = nil
	}
	w.UpdatedAt = updatedAt
	m.websites[id] = w
	return nil
}

func (m *MemStore) DeleteWebsite(_ context.Context, id uuid.UUID) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.websites[id]; !ok {
		return domain.ErrNotFound
	}
	delete(m.websites, id)
	for _, userPins := range m.pins {
		delete(userPins, id)
	}
	m.clearWebsiteAnalyticsLocked(id)
	m.clearWebsiteConfigLocked(id)
	m.deleteSharesByEntityLocked(domain.ShareEntityWebsite, id)
	return nil
}

func (m *MemStore) SetWebsitePinned(_ context.Context, userID, websiteID uuid.UUID, pinned bool, now time.Time) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if pinned {
		if m.pins[userID] == nil {
			m.pins[userID] = make(map[uuid.UUID]time.Time)
		}
		if _, exists := m.pins[userID][websiteID]; !exists {
			m.pins[userID][websiteID] = now
		}
		return nil
	}
	if m.pins[userID] != nil {
		delete(m.pins[userID], websiteID)
	}
	return nil
}

func cloneFloat64Ptr(p *float64) *float64 {
	if p == nil {
		return nil
	}
	v := *p
	return &v
}

func cloneDataProperty(p store.DataProperty) store.DataProperty {
	if p.StringValue != nil {
		v := *p.StringValue
		p.StringValue = &v
	}
	p.NumberValue = cloneFloat64Ptr(p.NumberValue)
	if p.DateValue != nil {
		t := *p.DateValue
		p.DateValue = &t
	}
	return p
}

func cloneDataProperties(props []store.DataProperty) []store.DataProperty {
	if len(props) == 0 {
		return nil
	}
	out := make([]store.DataProperty, len(props))
	for i, p := range props {
		out[i] = cloneDataProperty(p)
	}
	return out
}

func cloneEventEnvelope(ev store.EventEnvelope) store.EventEnvelope {
	ev.LCP = cloneFloat64Ptr(ev.LCP)
	ev.INP = cloneFloat64Ptr(ev.INP)
	ev.CLS = cloneFloat64Ptr(ev.CLS)
	ev.FCP = cloneFloat64Ptr(ev.FCP)
	ev.TTFB = cloneFloat64Ptr(ev.TTFB)
	ev.Properties = cloneDataProperties(ev.Properties)
	if ev.Revenue != nil {
		r := *ev.Revenue
		ev.Revenue = &r
	}
	return ev
}

func cloneIdentifyEnvelope(env store.IdentifyEnvelope) store.IdentifyEnvelope {
	env.Properties = cloneDataProperties(env.Properties)
	return env
}

// backfillMemSession fills empty identity and geo fields on an existing session
// without overwriting already-populated values, returning true if s changed.
func backfillMemSession(s *MemSession, distinctID, country, region, city string) bool {
	updated := false
	if s.DistinctID == "" && distinctID != "" {
		s.DistinctID = distinctID
		updated = true
	}
	if s.Country == "" && country != "" {
		s.Country = country
		if s.Region == "" && region != "" {
			s.Region = region
		}
		if s.City == "" && city != "" {
			s.City = city
		}
		updated = true
	}
	return updated
}

func (m *MemStore) IngestEvents(_ context.Context, batch []store.EventEnvelope) error {
	if len(batch) == 0 {
		return nil
	}
	m.mu.Lock()
	defer m.mu.Unlock()

	for _, raw := range batch {
		ev := cloneEventEnvelope(raw)
		if ev.EventID == uuid.Nil {
			ev.EventID = uuid.New()
		}
		if ev.EventType == 0 {
			ev.EventType = 1
		}

		if existing, ok := m.analyticsSessions[ev.SessionID]; !ok {
			m.analyticsSessions[ev.SessionID] = MemSession{
				SessionID:  ev.SessionID,
				WebsiteID:  ev.WebsiteID,
				Browser:    ev.Browser,
				OS:         ev.OS,
				Device:     ev.Device,
				Screen:     ev.Screen,
				Language:   ev.Language,
				Country:    ev.Country,
				Region:     ev.Region,
				City:       ev.City,
				DistinctID: ev.DistinctID,
				CreatedAt:  ev.CreatedAt,
			}
		} else if backfillMemSession(&existing, ev.DistinctID, ev.Country, ev.Region, ev.City) {
			m.analyticsSessions[ev.SessionID] = existing
		}

		m.events = append(m.events, ev)
		if len(ev.Properties) > 0 {
			m.eventData[ev.EventID] = cloneDataProperties(ev.Properties)
		}
		if ev.Revenue != nil {
			revEventName := ev.Revenue.EventName
			if revEventName == "" {
				revEventName = ev.EventName
			}
			m.revenues = append(m.revenues, MemRevenue{
				RevenueID: uuid.New(),
				WebsiteID: ev.WebsiteID,
				SessionID: ev.SessionID,
				EventID:   ev.EventID,
				EventName: revEventName,
				Currency:  ev.Revenue.Currency,
				Amount:    ev.Revenue.Amount,
				CreatedAt: ev.CreatedAt,
			})
		}
	}
	return nil
}

func (m *MemStore) IngestIdentify(_ context.Context, batch []store.IdentifyEnvelope) error {
	if len(batch) == 0 {
		return nil
	}
	m.mu.Lock()
	defer m.mu.Unlock()

	for _, raw := range batch {
		env := cloneIdentifyEnvelope(raw)
		if existing, ok := m.analyticsSessions[env.SessionID]; !ok {
			m.analyticsSessions[env.SessionID] = MemSession{
				SessionID:  env.SessionID,
				WebsiteID:  env.WebsiteID,
				Browser:    env.Browser,
				OS:         env.OS,
				Device:     env.Device,
				Screen:     env.Screen,
				Language:   env.Language,
				Country:    env.Country,
				Region:     env.Region,
				City:       env.City,
				DistinctID: env.DistinctID,
				CreatedAt:  env.CreatedAt,
			}
		} else if backfillMemSession(&existing, env.DistinctID, env.Country, env.Region, env.City) {
			m.analyticsSessions[env.SessionID] = existing
		}

		if env.DistinctID != "" {
			m.recordSessionLinkLocked(env.WebsiteID, env.SessionID, env.DistinctID, env.CreatedAt)
		}
		if len(env.Properties) > 0 {
			if m.sessionData[env.SessionID] == nil {
				m.sessionData[env.SessionID] = make(map[string]memSessionProp)
			}
			for _, prop := range env.Properties {
				existing := m.sessionData[env.SessionID][prop.Key]
				distinctID := env.DistinctID
				if distinctID == "" {
					distinctID = existing.DistinctID
				}
				m.sessionData[env.SessionID][prop.Key] = memSessionProp{
					DataProperty: cloneDataProperty(prop),
					WebsiteID:    env.WebsiteID,
					DistinctID:   distinctID,
					CreatedAt:    env.CreatedAt,
				}
			}
		}
		m.identifies = append(m.identifies, env)
	}
	return nil
}

func (m *MemStore) ClaimAnonymousSession(_ context.Context, req store.ClaimSessionRequest) (bool, error) {
	if req.DistinctID == "" {
		return false, domain.ErrValidation
	}
	m.mu.Lock()
	defer m.mu.Unlock()

	if siteLinks := m.sessionLinks[req.WebsiteID]; siteLinks != nil {
		for existing := range siteLinks[req.SessionID] {
			if existing != "" && existing != req.DistinctID {
				return false, nil
			}
		}
	}
	if sess, ok := m.analyticsSessions[req.SessionID]; ok && sess.WebsiteID == req.WebsiteID {
		if sess.DistinctID != "" && sess.DistinctID != req.DistinctID {
			return false, nil
		}
	}

	m.recordSessionLinkLocked(req.WebsiteID, req.SessionID, req.DistinctID, req.CreatedAt)
	return true, nil
}

func (m *MemStore) ResetWebsiteData(_ context.Context, websiteID uuid.UUID, resetAt time.Time) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	w, ok := m.websites[websiteID]
	if !ok {
		return domain.ErrNotFound
	}
	m.clearWebsiteAnalyticsLocked(websiteID)
	t := resetAt
	w.ResetAt = &t
	w.UpdatedAt = resetAt
	m.websites[websiteID] = w
	return nil
}

func (m *MemStore) recordSessionLinkLocked(websiteID, sessionID uuid.UUID, distinctID string, createdAt time.Time) {
	if m.sessionLinks[websiteID] == nil {
		m.sessionLinks[websiteID] = make(map[uuid.UUID]map[string]time.Time)
	}
	if m.sessionLinks[websiteID][sessionID] == nil {
		m.sessionLinks[websiteID][sessionID] = make(map[string]time.Time)
	}
	if _, exists := m.sessionLinks[websiteID][sessionID][distinctID]; !exists {
		m.sessionLinks[websiteID][sessionID][distinctID] = createdAt
	}
}

func (m *MemStore) clearWebsiteAnalyticsLocked(websiteID uuid.UUID) {
	keptEvents := m.events[:0]
	for _, ev := range m.events {
		if ev.WebsiteID == websiteID {
			delete(m.eventData, ev.EventID)
			continue
		}
		keptEvents = append(keptEvents, ev)
	}
	m.events = keptEvents

	keptIdentifies := m.identifies[:0]
	for _, env := range m.identifies {
		if env.WebsiteID != websiteID {
			keptIdentifies = append(keptIdentifies, env)
		}
	}
	m.identifies = keptIdentifies

	keptRevenues := m.revenues[:0]
	for _, rev := range m.revenues {
		if rev.WebsiteID != websiteID {
			keptRevenues = append(keptRevenues, rev)
		}
	}
	m.revenues = keptRevenues

	for sid, sess := range m.analyticsSessions {
		if sess.WebsiteID == websiteID {
			delete(m.analyticsSessions, sid)
			delete(m.sessionData, sid)
		}
	}
	delete(m.sessionLinks, websiteID)
	m.clearWebsitePhase7Locked(websiteID)
}

// IngestedEvents returns recorded EventEnvelopes for websiteID (for unit & handler tests).
func (m *MemStore) IngestedEvents(websiteID uuid.UUID) []store.EventEnvelope {
	m.mu.RLock()
	defer m.mu.RUnlock()
	var out []store.EventEnvelope
	for _, ev := range m.events {
		if ev.WebsiteID == websiteID {
			out = append(out, cloneEventEnvelope(ev))
		}
	}
	return out
}

// IngestedIdentifies returns recorded IdentifyEnvelopes for websiteID (for unit & handler tests).
func (m *MemStore) IngestedIdentifies(websiteID uuid.UUID) []store.IdentifyEnvelope {
	m.mu.RLock()
	defer m.mu.RUnlock()
	var out []store.IdentifyEnvelope
	for _, env := range m.identifies {
		if env.WebsiteID == websiteID {
			out = append(out, cloneIdentifyEnvelope(env))
		}
	}
	return out
}

// IngestedRevenues returns recorded MemRevenue rows for websiteID (for unit & handler tests).
func (m *MemStore) IngestedRevenues(websiteID uuid.UUID) []MemRevenue {
	m.mu.RLock()
	defer m.mu.RUnlock()
	var out []MemRevenue
	for _, rev := range m.revenues {
		if rev.WebsiteID == websiteID {
			out = append(out, rev)
		}
	}
	return out
}

// SessionLinks returns recorded MemSessionLink rows for websiteID (for unit & handler tests).
func (m *MemStore) SessionLinks(websiteID uuid.UUID) []MemSessionLink {
	m.mu.RLock()
	defer m.mu.RUnlock()
	var out []MemSessionLink
	for sid, links := range m.sessionLinks[websiteID] {
		for distinctID, createdAt := range links {
			out = append(out, MemSessionLink{
				WebsiteID:  websiteID,
				SessionID:  sid,
				DistinctID: distinctID,
				CreatedAt:  createdAt,
			})
		}
	}
	return out
}

// SessionProperties returns recorded session_data properties for sessionID (for unit & handler tests).
func (m *MemStore) SessionProperties(sessionID uuid.UUID) map[string]store.DataProperty {
	m.mu.RLock()
	defer m.mu.RUnlock()
	props := m.sessionData[sessionID]
	if len(props) == 0 {
		return nil
	}
	out := make(map[string]store.DataProperty, len(props))
	for k, v := range props {
		out[k] = cloneDataProperty(v.DataProperty)
	}
	return out
}

// EventProperties returns recorded event_data properties for eventID (for unit & handler tests).
func (m *MemStore) EventProperties(eventID uuid.UUID) []store.DataProperty {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return cloneDataProperties(m.eventData[eventID])
}

// AnalyticsSession returns the recorded MemSession for sessionID (for unit & handler tests).
func (m *MemStore) AnalyticsSession(sessionID uuid.UUID) (MemSession, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	sess, ok := m.analyticsSessions[sessionID]
	return sess, ok
}

func (m *MemStore) clearWebsiteConfigLocked(websiteID uuid.UUID) {
	for id, seg := range m.segments {
		if seg.WebsiteID == websiteID {
			delete(m.segments, id)
		}
	}
	for id, coh := range m.cohorts {
		if coh.WebsiteID == websiteID {
			delete(m.cohorts, id)
		}
	}
	for id, ann := range m.annotations {
		if ann.WebsiteID == websiteID {
			delete(m.annotations, id)
		}
	}
	for id, f := range m.funnels {
		if f.WebsiteID == websiteID {
			delete(m.funnels, id)
		}
	}
	for id, g := range m.goals {
		if g.WebsiteID == websiteID {
			delete(m.goals, id)
		}
	}
}

func normalizeMemListPagination(limit, offset int) (int, int) {
	if limit <= 0 {
		limit = 50
	} else if limit > 1000 {
		limit = 1000
	}
	if offset < 0 {
		offset = 0
	}
	return limit, offset
}

func cloneSegment(seg domain.Segment) domain.Segment {
	seg.Type = "segment"
	if seg.Parameters.Filters == nil {
		seg.Parameters.Filters = []domain.FilterRule{}
	} else {
		seg.Parameters.Filters = slices.Clone(seg.Parameters.Filters)
	}
	if seg.Parameters.SessionPropertyFilters != nil {
		seg.Parameters.SessionPropertyFilters = slices.Clone(seg.Parameters.SessionPropertyFilters)
	}
	return seg
}

func cloneCohort(coh domain.Cohort) domain.Cohort {
	coh.Type = "cohort"
	if coh.Definition.Filters == nil {
		coh.Definition.Filters = []domain.FilterRule{}
	} else {
		coh.Definition.Filters = slices.Clone(coh.Definition.Filters)
	}
	return coh
}

func cloneAnnotation(ann domain.Annotation) domain.Annotation {
	if ann.UserID != nil {
		id := *ann.UserID
		ann.UserID = &id
	}
	return ann
}

func (m *MemStore) ListSegments(_ context.Context, websiteID uuid.UUID, search string, limit, offset int) ([]domain.Segment, int, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	limit, offset = normalizeMemListPagination(limit, offset)
	q := strings.ToLower(strings.TrimSpace(search))

	var matched []domain.Segment
	for _, seg := range m.segments {
		if seg.WebsiteID != websiteID {
			continue
		}
		if q != "" && !strings.Contains(strings.ToLower(seg.Name), q) {
			continue
		}
		matched = append(matched, cloneSegment(seg))
	}
	sort.Slice(matched, func(i, j int) bool {
		if !matched[i].CreatedAt.Equal(matched[j].CreatedAt) {
			return matched[i].CreatedAt.After(matched[j].CreatedAt)
		}
		if matched[i].Name != matched[j].Name {
			return matched[i].Name < matched[j].Name
		}
		return matched[i].ID.String() < matched[j].ID.String()
	})

	total := len(matched)
	if offset >= total {
		return []domain.Segment{}, total, nil
	}
	end := min(offset+limit, total)
	return matched[offset:end], total, nil
}

func (m *MemStore) GetSegment(_ context.Context, websiteID, segmentID uuid.UUID) (domain.Segment, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	seg, ok := m.segments[segmentID]
	if !ok || seg.WebsiteID != websiteID {
		return domain.Segment{}, domain.ErrNotFound
	}
	return cloneSegment(seg), nil
}

func (m *MemStore) CreateSegment(_ context.Context, seg domain.Segment) (domain.Segment, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	if seg.ID == uuid.Nil {
		seg.ID = uuid.New()
	}
	now := time.Now().UTC()
	if seg.CreatedAt.IsZero() {
		seg.CreatedAt = now
	}
	if seg.UpdatedAt.IsZero() {
		seg.UpdatedAt = seg.CreatedAt
	}
	stored := cloneSegment(seg)
	m.segments[stored.ID] = stored
	return cloneSegment(stored), nil
}

func (m *MemStore) UpdateSegment(_ context.Context, seg domain.Segment) (domain.Segment, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	existing, ok := m.segments[seg.ID]
	if !ok || existing.WebsiteID != seg.WebsiteID {
		return domain.Segment{}, domain.ErrNotFound
	}
	if seg.UpdatedAt.IsZero() {
		seg.UpdatedAt = time.Now().UTC()
	}
	seg.CreatedAt = existing.CreatedAt
	stored := cloneSegment(seg)
	m.segments[stored.ID] = stored
	return cloneSegment(stored), nil
}

func (m *MemStore) DeleteSegment(_ context.Context, websiteID, segmentID uuid.UUID) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	existing, ok := m.segments[segmentID]
	if !ok || existing.WebsiteID != websiteID {
		return domain.ErrNotFound
	}
	delete(m.segments, segmentID)
	return nil
}

func (m *MemStore) ListCohorts(_ context.Context, websiteID uuid.UUID, search string, limit, offset int) ([]domain.Cohort, int, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	limit, offset = normalizeMemListPagination(limit, offset)
	q := strings.ToLower(strings.TrimSpace(search))

	var matched []domain.Cohort
	for _, coh := range m.cohorts {
		if coh.WebsiteID != websiteID {
			continue
		}
		if q != "" && !strings.Contains(strings.ToLower(coh.Name), q) {
			continue
		}
		matched = append(matched, cloneCohort(coh))
	}
	sort.Slice(matched, func(i, j int) bool {
		if !matched[i].CreatedAt.Equal(matched[j].CreatedAt) {
			return matched[i].CreatedAt.After(matched[j].CreatedAt)
		}
		if matched[i].Name != matched[j].Name {
			return matched[i].Name < matched[j].Name
		}
		return matched[i].ID.String() < matched[j].ID.String()
	})

	total := len(matched)
	if offset >= total {
		return []domain.Cohort{}, total, nil
	}
	end := min(offset+limit, total)
	return matched[offset:end], total, nil
}

func (m *MemStore) GetCohort(_ context.Context, websiteID, cohortID uuid.UUID) (domain.Cohort, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	coh, ok := m.cohorts[cohortID]
	if !ok || coh.WebsiteID != websiteID {
		return domain.Cohort{}, domain.ErrNotFound
	}
	return cloneCohort(coh), nil
}

func (m *MemStore) CreateCohort(_ context.Context, coh domain.Cohort) (domain.Cohort, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	if coh.ID == uuid.Nil {
		coh.ID = uuid.New()
	}
	now := time.Now().UTC()
	if coh.CreatedAt.IsZero() {
		coh.CreatedAt = now
	}
	if coh.UpdatedAt.IsZero() {
		coh.UpdatedAt = coh.CreatedAt
	}
	stored := cloneCohort(coh)
	m.cohorts[stored.ID] = stored
	return cloneCohort(stored), nil
}

func (m *MemStore) UpdateCohort(_ context.Context, coh domain.Cohort) (domain.Cohort, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	existing, ok := m.cohorts[coh.ID]
	if !ok || existing.WebsiteID != coh.WebsiteID {
		return domain.Cohort{}, domain.ErrNotFound
	}
	if coh.UpdatedAt.IsZero() {
		coh.UpdatedAt = time.Now().UTC()
	}
	coh.CreatedAt = existing.CreatedAt
	stored := cloneCohort(coh)
	m.cohorts[stored.ID] = stored
	return cloneCohort(stored), nil
}

func (m *MemStore) DeleteCohort(_ context.Context, websiteID, cohortID uuid.UUID) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	existing, ok := m.cohorts[cohortID]
	if !ok || existing.WebsiteID != websiteID {
		return domain.ErrNotFound
	}
	delete(m.cohorts, cohortID)
	return nil
}

func (m *MemStore) ListAnnotations(_ context.Context, websiteID uuid.UUID, startAt, endAt *time.Time, search string, limit, offset int) ([]domain.Annotation, int, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	limit, offset = normalizeMemListPagination(limit, offset)
	q := strings.ToLower(strings.TrimSpace(search))

	var matched []domain.Annotation
	for _, ann := range m.annotations {
		if ann.WebsiteID != websiteID {
			continue
		}
		if startAt != nil && ann.EventDate.Before(*startAt) {
			continue
		}
		if endAt != nil && ann.EventDate.After(*endAt) {
			continue
		}
		if q != "" && !strings.Contains(strings.ToLower(ann.Title), q) && !strings.Contains(strings.ToLower(ann.Description), q) {
			continue
		}
		matched = append(matched, cloneAnnotation(ann))
	}
	sort.Slice(matched, func(i, j int) bool {
		if !matched[i].EventDate.Equal(matched[j].EventDate) {
			return matched[i].EventDate.After(matched[j].EventDate)
		}
		if !matched[i].CreatedAt.Equal(matched[j].CreatedAt) {
			return matched[i].CreatedAt.After(matched[j].CreatedAt)
		}
		return matched[i].ID.String() < matched[j].ID.String()
	})

	total := len(matched)
	if offset >= total {
		return []domain.Annotation{}, total, nil
	}
	end := min(offset+limit, total)
	return matched[offset:end], total, nil
}

func (m *MemStore) GetAnnotation(_ context.Context, websiteID, annotationID uuid.UUID) (domain.Annotation, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	ann, ok := m.annotations[annotationID]
	if !ok || ann.WebsiteID != websiteID {
		return domain.Annotation{}, domain.ErrNotFound
	}
	return cloneAnnotation(ann), nil
}

func (m *MemStore) CreateAnnotation(_ context.Context, ann domain.Annotation) (domain.Annotation, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	if ann.ID == uuid.Nil {
		ann.ID = uuid.New()
	}
	now := time.Now().UTC()
	if ann.CreatedAt.IsZero() {
		ann.CreatedAt = now
	}
	if ann.UpdatedAt.IsZero() {
		ann.UpdatedAt = ann.CreatedAt
	}
	stored := cloneAnnotation(ann)
	m.annotations[stored.ID] = stored
	return cloneAnnotation(stored), nil
}

func (m *MemStore) UpdateAnnotation(_ context.Context, ann domain.Annotation) (domain.Annotation, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	existing, ok := m.annotations[ann.ID]
	if !ok || existing.WebsiteID != ann.WebsiteID {
		return domain.Annotation{}, domain.ErrNotFound
	}
	if ann.UpdatedAt.IsZero() {
		ann.UpdatedAt = time.Now().UTC()
	}
	ann.UserID = existing.UserID
	ann.CreatedAt = existing.CreatedAt
	stored := cloneAnnotation(ann)
	m.annotations[stored.ID] = stored
	return cloneAnnotation(stored), nil
}

func (m *MemStore) DeleteAnnotation(_ context.Context, websiteID, annotationID uuid.UUID) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	existing, ok := m.annotations[annotationID]
	if !ok || existing.WebsiteID != websiteID {
		return domain.ErrNotFound
	}
	delete(m.annotations, annotationID)
	return nil
}

// --- AnalyticsStore implementation ---

const memMaxRegexLength = 256

type memVisitKey struct {
	sessionID uuid.UUID
	visitID   uuid.UUID
}

func memValidateTimezone(tz string) (string, *time.Location, error) {
	if tz == "" || strings.EqualFold(tz, "utc") {
		return "UTC", time.UTC, nil
	}
	if len(tz) > 64 {
		return "", nil, fmt.Errorf("%w: timezone too long", domain.ErrValidation)
	}
	canonical, loc, err := store.ParseTimezone(tz)
	if err != nil {
		return "", nil, fmt.Errorf("%w: %v", domain.ErrValidation, err)
	}
	return canonical, loc, nil
}

func memSplitCommaValues(v string) []string {
	if v == "" {
		return []string{""}
	}
	parts := strings.Split(v, ",")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		if p != "" {
			out = append(out, p)
		}
	}
	if len(out) == 0 {
		return []string{""}
	}
	return out
}

func memStripWWW(host string) string {
	return strings.TrimPrefix(host, "www.")
}

func memLeft2Lower(s string) string {
	if len(s) > 2 {
		s = s[:2]
	}
	return strings.ToLower(s)
}

func (m *MemStore) resolveFilterLocked(ctx context.Context, filter store.AnalyticsFilter) (store.AnalyticsFilter, error) {
	if filter.SegmentID != nil {
		seg, ok := m.segments[*filter.SegmentID]
		if !ok || seg.WebsiteID != filter.WebsiteID {
			return store.AnalyticsFilter{}, domain.ErrNotFound
		}
		for _, r := range seg.Parameters.Filters {
			filter.Predicates = append(filter.Predicates, store.FilterPredicate{
				Field:    r.Name,
				Operator: store.FilterOperator(r.Operator),
				Value:    r.Value,
			})
		}
		for _, pf := range seg.Parameters.SessionPropertyFilters {
			filter.PropertyFilters = append(filter.PropertyFilters, store.PropertyFilterPredicate{
				Scope:    "session",
				Key:      pf.PropertyName,
				DataType: pf.DataType,
				Operator: store.FilterOperator(pf.Operator),
				Value:    pf.Value,
			})
		}
		if seg.Parameters.Match != "" && filter.Match == "" {
			filter.Match = seg.Parameters.Match
		}
	}

	if filter.CohortID != nil && filter.CohortFilter == nil {
		coh, ok := m.cohorts[*filter.CohortID]
		if !ok || coh.WebsiteID != filter.WebsiteID {
			return store.AnalyticsFilter{}, domain.ErrNotFound
		}
		cStart, cEnd, err := memParseCohortDateRange(coh.Definition.DateRange, time.Now().UTC())
		if err != nil {
			return store.AnalyticsFilter{}, err
		}
		preds := make([]store.FilterPredicate, 0, len(coh.Definition.Filters))
		for _, r := range coh.Definition.Filters {
			preds = append(preds, store.FilterPredicate{
				Field:    r.Name,
				Operator: store.FilterOperator(r.Operator),
				Value:    r.Value,
			})
		}
		filter.CohortFilter = &store.ResolvedCohortFilter{
			StartAt:     cStart,
			EndAt:       cEnd,
			Match:       coh.Definition.Match,
			Predicates:  preds,
			ActionType:  coh.Definition.Action.Type,
			ActionValue: coh.Definition.Action.Value,
		}
	}
	_ = ctx
	return filter, nil
}

func memParseCohortDateRange(dateRange string, now time.Time) (time.Time, time.Time, error) {
	if strings.HasPrefix(dateRange, "range:") {
		parts := strings.Split(dateRange, ":")
		if len(parts) != 3 {
			return time.Time{}, time.Time{}, fmt.Errorf("%w: invalid cohort date range", domain.ErrValidation)
		}
		startMS, err1 := strconv.ParseInt(parts[1], 10, 64)
		endMS, err2 := strconv.ParseInt(parts[2], 10, 64)
		if err1 != nil || err2 != nil {
			return time.Time{}, time.Time{}, fmt.Errorf("%w: invalid cohort range timestamps", domain.ErrValidation)
		}
		return time.UnixMilli(startMS).UTC(), time.UnixMilli(endMS).UTC(), nil
	}
	if start, end, ok := store.ParsePeriod(dateRange, now, time.UTC); ok {
		return start, end, nil
	}
	return time.Time{}, time.Time{}, fmt.Errorf("%w: unsupported cohort dateRange %q", domain.ErrValidation, dateRange)
}

func compileMemPredicateRegex(pattern string) (*regexp.Regexp, error) {
	if pattern == "" || len(pattern) > memMaxRegexLength {
		return nil, fmt.Errorf("%w: invalid regex pattern length", domain.ErrValidation)
	}
	re, err := regexp.Compile("(?i)" + pattern)
	if err != nil {
		return nil, fmt.Errorf("%w: invalid regex pattern: %v", domain.ErrValidation, err)
	}
	return re, nil
}

type compiledPredicate struct {
	pred        store.FilterPredicate
	isSession   bool
	isInt       bool
	intVals     []int16
	strVals     []string
	lowerVal    string
	re          *regexp.Regexp
	selfRefNote bool
}

func compilePredicates(preds []store.FilterPredicate, match string) ([]compiledPredicate, error) {
	if match != "" && match != "all" && match != "any" {
		return nil, fmt.Errorf("%w: invalid match mode %q", domain.ErrValidation, match)
	}
	out := make([]compiledPredicate, 0, len(preds))
	for _, p := range preds {
		if !isValidFilterField(p.Field) {
			return nil, fmt.Errorf("%w: unsupported filter field %q", domain.ErrValidation, p.Field)
		}
		cp := compiledPredicate{
			pred:        p,
			isSession:   store.IsSessionMetric(p.Field),
			isInt:       p.Field == "eventType",
			lowerVal:    strings.ToLower(p.Value),
			selfRefNote: p.Field == "referrer" || p.Field == "domain",
		}
		if cp.isInt {
			if p.Operator != store.OpEq && p.Operator != store.OpNeq {
				return nil, fmt.Errorf("%w: unsupported operator %q for integer field %q", domain.ErrValidation, p.Operator, p.Field)
			}
			raw := memSplitCommaValues(p.Value)
			cp.intVals = make([]int16, 0, len(raw))
			for _, item := range raw {
				n, err := strconv.ParseInt(strings.TrimSpace(item), 10, 16)
				if err != nil {
					return nil, fmt.Errorf("%w: invalid integer filter value %q", domain.ErrValidation, item)
				}
				cp.intVals = append(cp.intVals, int16(n))
			}
		} else {
			switch p.Operator {
			case store.OpEq, store.OpNeq:
				cp.strVals = memSplitCommaValues(p.Value)
			case store.OpContains, store.OpNotContains, store.OpStartsWith, store.OpEndsWith, store.OpSet, store.OpNotSet:
			case store.OpRegex, store.OpNotRegex:
				re, err := compileMemPredicateRegex(p.Value)
				if err != nil {
					return nil, err
				}
				cp.re = re
			default:
				return nil, fmt.Errorf("%w: unsupported filter operator %q", domain.ErrValidation, p.Operator)
			}
		}
		out = append(out, cp)
	}
	return out, nil
}

func (cp compiledPredicate) eval(ev store.EventEnvelope, sess MemSession) bool {
	if cp.isInt {
		matched := slices.Contains(cp.intVals, ev.EventType)
		if cp.pred.Operator == store.OpEq {
			return matched
		}
		return !matched
	}

	val := memEventOrSessionField(cp.pred.Field, ev, sess)
	switch cp.pred.Operator {
	case store.OpEq:
		return slices.Contains(cp.strVals, val)
	case store.OpNeq:
		return !slices.Contains(cp.strVals, val)
	case store.OpContains:
		return strings.Contains(strings.ToLower(val), cp.lowerVal)
	case store.OpNotContains:
		return !strings.Contains(strings.ToLower(val), cp.lowerVal)
	case store.OpStartsWith:
		return strings.HasPrefix(strings.ToLower(val), cp.lowerVal)
	case store.OpEndsWith:
		return strings.HasSuffix(strings.ToLower(val), cp.lowerVal)
	case store.OpRegex:
		return cp.re.MatchString(val)
	case store.OpNotRegex:
		return !cp.re.MatchString(val)
	case store.OpSet:
		return val != ""
	case store.OpNotSet:
		return val == ""
	default:
		return false
	}
}

func memEventOrSessionField(field string, ev store.EventEnvelope, sess MemSession) string {
	switch field {
	case "path", "entry", "exit":
		return ev.URLPath
	case "referrer", "domain":
		return ev.ReferrerDomain
	case "hostname":
		return ev.Hostname
	case "title":
		return ev.PageTitle
	case "query":
		return ev.URLQuery
	case "event":
		return ev.EventName
	case "tag":
		return ev.Tag
	case "utmSource":
		return ev.UTMSource
	case "utmMedium":
		return ev.UTMMedium
	case "utmCampaign":
		return ev.UTMCampaign
	case "utmContent":
		return ev.UTMContent
	case "utmTerm":
		return ev.UTMTerm
	case "browser":
		return sess.Browser
	case "os":
		return sess.OS
	case "device":
		return sess.Device
	case "screen":
		return sess.Screen
	case "language":
		return memLeft2Lower(sess.Language)
	case "country":
		return strings.TrimSpace(sess.Country)
	case "region":
		return sess.Region
	case "city":
		return sess.City
	case "distinctId":
		return sess.DistinctID
	default:
		return ""
	}
}

func matchCompiledPredicates(compiled []compiledPredicate, match string, ev store.EventEnvelope, sess MemSession, hasSess bool) bool {
	if len(compiled) == 0 {
		return true
	}
	isOr := match == "any"
	hasOr := false
	orMatched := false

	for _, cp := range compiled {
		if cp.isSession && !hasSess {
			if cp.pred.Field == "eventType" || !isOr {
				return false
			}
			continue
		}
		if cp.selfRefNote {
			if ev.ReferrerDomain != "" && ev.ReferrerDomain == memStripWWW(ev.Hostname) {
				return false
			}
		}
		ok := cp.eval(ev, sess)
		if cp.pred.Field == "eventType" || !isOr {
			if !ok {
				return false
			}
		} else {
			hasOr = true
			if ok {
				orMatched = true
			}
		}
	}
	if hasOr && !orMatched {
		return false
	}
	return true
}

type compiledPropFilter struct {
	pf      store.PropertyFilterPredicate
	numVal  float64
	dateStr string
	strVals []string
	lower   string
	re      *regexp.Regexp
}

func compilePropertyFilters(filters []store.PropertyFilterPredicate) ([]compiledPropFilter, error) {
	out := make([]compiledPropFilter, 0, len(filters))
	for _, pf := range filters {
		if pf.Scope != "event" && pf.Scope != "session" {
			return nil, fmt.Errorf("%w: invalid property filter scope %q", domain.ErrValidation, pf.Scope)
		}
		cp := compiledPropFilter{pf: pf, lower: strings.ToLower(pf.Value)}
		switch pf.DataType {
		case store.DataTypeNumber:
			num, err := strconv.ParseFloat(pf.Value, 64)
			if err != nil {
				return nil, fmt.Errorf("%w: invalid numeric property value %q", domain.ErrValidation, pf.Value)
			}
			cp.numVal = num
			switch pf.Operator {
			case store.OpEq, store.OpNeq, store.OpGT, store.OpLT, store.OpGTE, store.OpLTE:
			default:
				return nil, fmt.Errorf("%w: unsupported numeric operator %q", domain.ErrValidation, pf.Operator)
			}
		case store.DataTypeDate:
			parsed, err := parseMemPropDateValue(pf.Value)
			if err != nil {
				return nil, err
			}
			cp.dateStr = parsed
			switch pf.Operator {
			case store.OpBefore, store.OpAfter, store.OpEq, store.OpNeq:
			default:
				return nil, fmt.Errorf("%w: unsupported date operator %q", domain.ErrValidation, pf.Operator)
			}
		case store.DataTypeArray:
			if pf.Value == "" {
				return nil, fmt.Errorf("%w: empty array property value", domain.ErrValidation)
			}
			switch pf.Operator {
			case store.OpContains, store.OpEq, store.OpNotContains, store.OpNeq:
			default:
				return nil, fmt.Errorf("%w: unsupported array operator %q", domain.ErrValidation, pf.Operator)
			}
		case store.DataTypeBoolean:
			switch pf.Operator {
			case store.OpTrue, store.OpFalse:
			case store.OpEq, store.OpNeq:
				cp.strVals = memSplitCommaValues(pf.Value)
			default:
				return nil, fmt.Errorf("%w: unsupported boolean operator %q", domain.ErrValidation, pf.Operator)
			}
		case store.DataTypeString:
			switch pf.Operator {
			case store.OpEq, store.OpNeq:
				cp.strVals = memSplitCommaValues(pf.Value)
			case store.OpContains, store.OpNotContains, store.OpStartsWith, store.OpEndsWith, store.OpSet, store.OpNotSet:
			case store.OpRegex, store.OpNotRegex:
				re, err := compileMemPredicateRegex(pf.Value)
				if err != nil {
					return nil, err
				}
				cp.re = re
			default:
				return nil, fmt.Errorf("%w: unsupported string operator %q", domain.ErrValidation, pf.Operator)
			}
		default:
			return nil, fmt.Errorf("%w: invalid property data type %d", domain.ErrValidation, pf.DataType)
		}
		out = append(out, cp)
	}
	return out, nil
}

func parseMemPropDateValue(raw string) (string, error) {
	if raw == "" {
		return "", fmt.Errorf("%w: empty date property value", domain.ErrValidation)
	}
	for _, layout := range []string{"2006-01-02", time.RFC3339Nano, time.RFC3339} {
		if t, err := time.Parse(layout, raw); err == nil {
			return t.Format("2006-01-02"), nil
		}
	}
	return "", fmt.Errorf("%w: invalid date property value %q", domain.ErrValidation, raw)
}

func (cp compiledPropFilter) matchProp(prop store.DataProperty, loc *time.Location) bool {
	if prop.Key != cp.pf.Key || prop.DataType != cp.pf.DataType {
		return false
	}
	switch cp.pf.DataType {
	case store.DataTypeNumber:
		if prop.NumberValue == nil {
			return false
		}
		v := *prop.NumberValue
		switch cp.pf.Operator {
		case store.OpEq:
			return v == cp.numVal
		case store.OpNeq:
			return v != cp.numVal
		case store.OpGT:
			return v > cp.numVal
		case store.OpLT:
			return v < cp.numVal
		case store.OpGTE:
			return v >= cp.numVal
		case store.OpLTE:
			return v <= cp.numVal
		}
	case store.DataTypeDate:
		if prop.DateValue == nil {
			return false
		}
		d := prop.DateValue.In(loc).Format("2006-01-02")
		switch cp.pf.Operator {
		case store.OpBefore:
			return d < cp.dateStr
		case store.OpAfter:
			return d > cp.dateStr
		case store.OpEq:
			return d == cp.dateStr
		case store.OpNeq:
			return d != cp.dateStr
		}
	case store.DataTypeArray:
		raw := "[]"
		if prop.StringValue != nil && *prop.StringValue != "" {
			raw = *prop.StringValue
		}
		var arr []string
		if err := json.Unmarshal([]byte(raw), &arr); err != nil {
			var anyArr []any
			if err2 := json.Unmarshal([]byte(raw), &anyArr); err2 != nil {
				return false
			}
			for _, item := range anyArr {
				arr = append(arr, fmt.Sprint(item))
			}
		}
		has := slices.Contains(arr, cp.pf.Value)
		if cp.pf.Operator == store.OpContains || cp.pf.Operator == store.OpEq {
			return has
		}
		return !has
	case store.DataTypeBoolean:
		strVal := ""
		if prop.StringValue != nil {
			strVal = *prop.StringValue
		}
		switch cp.pf.Operator {
		case store.OpTrue:
			return strVal == "true"
		case store.OpFalse:
			return strVal == "false"
		case store.OpEq:
			return slices.Contains(cp.strVals, strVal)
		case store.OpNeq:
			return !slices.Contains(cp.strVals, strVal)
		}
	case store.DataTypeString:
		strVal := ""
		if prop.StringValue != nil {
			strVal = *prop.StringValue
		}
		switch cp.pf.Operator {
		case store.OpEq:
			return prop.StringValue != nil && slices.Contains(cp.strVals, strVal)
		case store.OpNeq:
			return !slices.Contains(cp.strVals, strVal)
		case store.OpContains:
			return prop.StringValue != nil && strings.Contains(strings.ToLower(strVal), cp.lower)
		case store.OpNotContains:
			return !strings.Contains(strings.ToLower(strVal), cp.lower)
		case store.OpStartsWith:
			return prop.StringValue != nil && strings.HasPrefix(strings.ToLower(strVal), cp.lower)
		case store.OpEndsWith:
			return prop.StringValue != nil && strings.HasSuffix(strings.ToLower(strVal), cp.lower)
		case store.OpRegex:
			return prop.StringValue != nil && cp.re.MatchString(strVal)
		case store.OpNotRegex:
			return !cp.re.MatchString(strVal)
		case store.OpSet:
			return strVal != ""
		case store.OpNotSet:
			return strVal == ""
		}
	}
	return false
}

func (m *MemStore) matchEventPropertiesLocked(ev store.EventEnvelope, props []compiledPropFilter, loc *time.Location) bool {
	if len(props) == 0 {
		return true
	}
	evProps := m.eventData[ev.EventID]
	sessProps := m.sessionData[ev.SessionID]

	for _, cp := range props {
		if cp.pf.Scope == "event" {
			matched := false
			for _, p := range evProps {
				if cp.matchProp(p, loc) {
					matched = true
					break
				}
			}
			if !matched {
				return false
			}
		} else {
			p, ok := sessProps[cp.pf.Key]
			if !ok || !cp.matchProp(p.DataProperty, loc) {
				return false
			}
		}
	}
	return true
}

func (m *MemStore) buildCohortSessionsLocked(websiteID uuid.UUID, cf *store.ResolvedCohortFilter) (map[uuid.UUID]bool, error) {
	if cf == nil {
		return nil, nil
	}
	if cf.ActionType != "" && cf.ActionType != "path" && cf.ActionType != "event" {
		return nil, fmt.Errorf("%w: invalid cohort action type %q", domain.ErrValidation, cf.ActionType)
	}
	compiled, err := compilePredicates(cf.Predicates, cf.Match)
	if err != nil {
		return nil, err
	}

	sessions := make(map[uuid.UUID]bool)
	for _, ev := range m.events {
		if ev.WebsiteID != websiteID || ev.EventType == 5 || ev.CreatedAt.Before(cf.StartAt) || ev.CreatedAt.After(cf.EndAt) {
			continue
		}
		if cf.ActionType == "event" && cf.ActionValue != "" {
			if ev.EventType != 2 || ev.EventName != cf.ActionValue {
				continue
			}
		} else if cf.ActionType == "path" && cf.ActionValue != "" {
			if ev.URLPath != cf.ActionValue {
				continue
			}
		}
		sess, hasSess := m.analyticsSessions[ev.SessionID]
		if !hasSess || sess.WebsiteID != websiteID {
			continue
		}
		if !matchCompiledPredicates(compiled, cf.Match, ev, sess, hasSess) {
			continue
		}
		sessions[ev.SessionID] = true
	}
	return sessions, nil
}

func (m *MemStore) buildNonBounceVisitsLocked(websiteID uuid.UUID, startAt, endAt time.Time) map[memVisitKey]bool {
	type counts struct {
		pvs    int
		custom int
	}
	byVisit := make(map[memVisitKey]counts)
	for _, ev := range m.events {
		if ev.WebsiteID != websiteID || ev.EventType == 5 || ev.CreatedAt.Before(startAt) || ev.CreatedAt.After(endAt) {
			continue
		}
		vk := memVisitKey{sessionID: ev.SessionID, visitID: ev.VisitID}
		c := byVisit[vk]
		if ev.EventType == 2 {
			c.custom++
		} else {
			c.pvs++
		}
		byVisit[vk] = c
	}
	out := make(map[memVisitKey]bool, len(byVisit))
	for vk, c := range byVisit {
		if c.pvs > 1 || (c.pvs == 1 && c.custom > 0) {
			out[vk] = true
		}
	}
	return out
}

type memPreparedFilter struct {
	loc             *time.Location
	preds           []compiledPredicate
	props           []compiledPropFilter
	cohortSessions  map[uuid.UUID]bool
	nonBounceVisits map[memVisitKey]bool
	filter          store.AnalyticsFilter
}

func (m *MemStore) prepareAnalyticsLocked(ctx context.Context, filter store.AnalyticsFilter) (memPreparedFilter, error) {
	resolved, err := m.resolveFilterLocked(ctx, filter)
	if err != nil {
		return memPreparedFilter{}, err
	}
	_, loc, err := memValidateTimezone(resolved.Timezone)
	if err != nil {
		return memPreparedFilter{}, err
	}
	preds, err := compilePredicates(resolved.Predicates, resolved.Match)
	if err != nil {
		return memPreparedFilter{}, err
	}
	props, err := compilePropertyFilters(resolved.PropertyFilters)
	if err != nil {
		return memPreparedFilter{}, err
	}
	cohortSessions, err := m.buildCohortSessionsLocked(resolved.WebsiteID, resolved.CohortFilter)
	if err != nil {
		return memPreparedFilter{}, err
	}
	var nonBounceVisits map[memVisitKey]bool
	if resolved.ExcludeBounce {
		nonBounceVisits = m.buildNonBounceVisitsLocked(resolved.WebsiteID, resolved.StartAt, resolved.EndAt)
	}
	return memPreparedFilter{
		loc:             loc,
		preds:           preds,
		props:           props,
		cohortSessions:  cohortSessions,
		nonBounceVisits: nonBounceVisits,
		filter:          resolved,
	}, nil
}

func (m *MemStore) eventMatchesLocked(pf memPreparedFilter, ev store.EventEnvelope) (MemSession, bool) {
	if ev.WebsiteID != pf.filter.WebsiteID || ev.EventType == 5 {
		return MemSession{}, false
	}
	if ev.CreatedAt.Before(pf.filter.StartAt) || ev.CreatedAt.After(pf.filter.EndAt) {
		return MemSession{}, false
	}
	if pf.cohortSessions != nil && !pf.cohortSessions[ev.SessionID] {
		return MemSession{}, false
	}
	if pf.nonBounceVisits != nil && !pf.nonBounceVisits[memVisitKey{sessionID: ev.SessionID, visitID: ev.VisitID}] {
		return MemSession{}, false
	}
	sess, hasSess := m.analyticsSessions[ev.SessionID]
	if hasSess && sess.WebsiteID != pf.filter.WebsiteID {
		hasSess = false
		sess = MemSession{}
	}
	if !matchCompiledPredicates(pf.preds, pf.filter.Match, ev, sess, hasSess) {
		return MemSession{}, false
	}
	if !m.matchEventPropertiesLocked(ev, pf.props, pf.loc) {
		return MemSession{}, false
	}
	return sess, true
}

func (m *MemStore) GetWebsiteStats(ctx context.Context, filter store.AnalyticsFilter) (domain.StatsSummary, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	pf, err := m.prepareAnalyticsLocked(ctx, filter)
	if err != nil {
		return domain.StatsSummary{}, err
	}

	type visitAgg struct {
		c              int64
		minTime        time.Time
		maxTime        time.Time
		hasCustomEvent bool
	}
	visits := make(map[memVisitKey]*visitAgg)
	for _, ev := range m.events {
		if _, ok := m.eventMatchesLocked(pf, ev); !ok {
			continue
		}
		vk := memVisitKey{sessionID: ev.SessionID, visitID: ev.VisitID}
		agg, exists := visits[vk]
		if !exists {
			agg = &visitAgg{minTime: ev.CreatedAt, maxTime: ev.CreatedAt}
			visits[vk] = agg
		} else {
			if ev.CreatedAt.Before(agg.minTime) {
				agg.minTime = ev.CreatedAt
			}
			if ev.CreatedAt.After(agg.maxTime) {
				agg.maxTime = ev.CreatedAt
			}
		}
		if ev.EventType == 2 {
			agg.hasCustomEvent = true
		} else {
			agg.c++
		}
	}

	var out domain.StatsSummary
	uniqueSessions := make(map[uuid.UUID]struct{})
	uniqueVisits := make(map[uuid.UUID]struct{})
	for vk, agg := range visits {
		if agg.c == 0 {
			continue
		}
		out.Pageviews += agg.c
		uniqueSessions[vk.sessionID] = struct{}{}
		uniqueVisits[vk.visitID] = struct{}{}
		if !pf.filter.ExcludeBounce && agg.c == 1 && !agg.hasCustomEvent {
			out.Bounces++
		}
		out.TotalTime += int64(math.Floor(agg.maxTime.Sub(agg.minTime).Seconds()))
	}
	out.Visitors = int64(len(uniqueSessions))
	out.Visits = int64(len(uniqueVisits))
	return out, nil
}

func formatMemSeriesBucket(ts time.Time, loc *time.Location, unit string) (string, error) {
	local := ts.In(loc)
	switch unit {
	case store.UnitMinute:
		return time.Date(local.Year(), local.Month(), local.Day(), local.Hour(), local.Minute(), 0, 0, time.UTC).Format("2006-01-02T15:04:05Z"), nil
	case store.UnitHour:
		return time.Date(local.Year(), local.Month(), local.Day(), local.Hour(), 0, 0, 0, time.UTC).Format("2006-01-02T15:04:05Z"), nil
	case store.UnitDay:
		return time.Date(local.Year(), local.Month(), local.Day(), 0, 0, 0, 0, time.UTC).Format("2006-01-02T15:04:05Z"), nil
	case store.UnitMonth:
		return time.Date(local.Year(), local.Month(), 1, 0, 0, 0, 0, time.UTC).Format("2006-01-02T15:04:05Z"), nil
	case store.UnitYear:
		return time.Date(local.Year(), time.January, 1, 0, 0, 0, 0, time.UTC).Format("2006-01-02T15:04:05Z"), nil
	default:
		return "", fmt.Errorf("%w: unsupported time unit %q", domain.ErrValidation, unit)
	}
}

func (m *MemStore) querySeriesLocked(pf memPreparedFilter, unit string) ([]domain.SeriesPoint, []domain.SeriesPoint, error) {
	if _, err := formatMemSeriesBucket(time.Now().UTC(), pf.loc, unit); err != nil {
		return nil, nil, err
	}
	pvBuckets := make(map[string]int64)
	sessBuckets := make(map[string]map[uuid.UUID]struct{})

	for _, ev := range m.events {
		if ev.EventType == 2 {
			continue
		}
		if _, ok := m.eventMatchesLocked(pf, ev); !ok {
			continue
		}
		key := store.FormatSeriesBucket(ev.CreatedAt, unit, pf.loc)
		pvBuckets[key]++
		if sessBuckets[key] == nil {
			sessBuckets[key] = make(map[uuid.UUID]struct{})
		}
		sessBuckets[key][ev.SessionID] = struct{}{}
	}

	keys := make([]string, 0, len(pvBuckets))
	for k := range pvBuckets {
		keys = append(keys, k)
	}
	sort.Strings(keys)

	pvs := make([]domain.SeriesPoint, 0, len(keys))
	sess := make([]domain.SeriesPoint, 0, len(keys))
	for _, k := range keys {
		pvs = append(pvs, domain.SeriesPoint{X: k, Y: pvBuckets[k]})
		sess = append(sess, domain.SeriesPoint{X: k, Y: int64(len(sessBuckets[k]))})
	}
	return store.ZeroFillSeries(pf.filter.StartAt, pf.filter.EndAt, unit, pf.filter.Timezone, pvs),
		store.ZeroFillSeries(pf.filter.StartAt, pf.filter.EndAt, unit, pf.filter.Timezone, sess),
		nil
}

func (m *MemStore) GetPageviewsSeries(ctx context.Context, filter store.AnalyticsFilter) (domain.PageviewsSeries, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	pf, err := m.prepareAnalyticsLocked(ctx, filter)
	if err != nil {
		return domain.PageviewsSeries{}, err
	}
	unit := pf.filter.Unit
	if unit == "" {
		unit = store.UnitDay
	}
	if _, err := formatMemSeriesBucket(time.Now().UTC(), pf.loc, unit); err != nil {
		return domain.PageviewsSeries{}, err
	}

	pvs, sess, err := m.querySeriesLocked(pf, unit)
	if err != nil {
		return domain.PageviewsSeries{}, err
	}
	out := domain.PageviewsSeries{
		Pageviews: pvs,
		Sessions:  sess,
		StartDate: pf.filter.StartAt,
		EndDate:   pf.filter.EndAt,
	}

	if pf.filter.Compare != "" {
		cmpStart, cmpEnd, ok := store.ComputeCompareRange(pf.filter.Compare, pf.filter.StartAt, pf.filter.EndAt, nil)
		if !ok {
			return domain.PageviewsSeries{}, fmt.Errorf("%w: unsupported compare mode %q", domain.ErrValidation, pf.filter.Compare)
		}
		if cmpEnd.Before(cmpStart) {
			out.Compare = &domain.PageviewsSeries{
				Pageviews: []domain.SeriesPoint{},
				Sessions:  []domain.SeriesPoint{},
				StartDate: cmpStart,
				EndDate:   cmpEnd,
			}
			return out, nil
		}
		cmpFilter := pf.filter
		cmpFilter.StartAt = cmpStart
		cmpFilter.EndAt = cmpEnd
		cmpFilter.Compare = ""

		cmpPF, err := m.prepareAnalyticsLocked(ctx, cmpFilter)
		if err != nil {
			return domain.PageviewsSeries{}, err
		}
		cmpPVs, cmpSess, err := m.querySeriesLocked(cmpPF, unit)
		if err != nil {
			return domain.PageviewsSeries{}, err
		}
		out.Compare = &domain.PageviewsSeries{
			Pageviews: cmpPVs,
			Sessions:  cmpSess,
			StartDate: cmpStart,
			EndDate:   cmpEnd,
		}
	}

	return out, nil
}

func normalizeMemMetricLimitOffset(limit, offset int) (int, int) {
	if limit <= 0 {
		limit = 500
	} else if limit > 10000 {
		limit = 10000
	}
	if offset < 0 {
		offset = 0
	}
	return limit, offset
}

func classifyChannelRaw(referrerDomain, urlQuery, utmMedium, utmSource, hostname string) string {
	ch := store.ClassifyChannel(referrerDomain, urlQuery, utmMedium, utmSource, hostname)
	if ch == "direct" && !(referrerDomain == "" && urlQuery == "") {
		return ""
	}
	return ch
}

func memEventMetricValue(metricType string, ev store.EventEnvelope) string {
	switch metricType {
	case "path":
		return ev.URLPath
	case "fullPath":
		if ev.URLPath == "" {
			return ""
		}
		if ev.URLQuery != "" {
			return ev.URLPath + "?" + ev.URLQuery
		}
		return ev.URLPath
	case "referrer", "domain":
		return ev.ReferrerDomain
	case "title":
		return ev.PageTitle
	case "query":
		return ev.URLQuery
	case "event":
		return ev.EventName
	case "tag":
		return ev.Tag
	case "hostname":
		return ev.Hostname
	case "utmSource":
		return ev.UTMSource
	case "utmMedium":
		return ev.UTMMedium
	case "utmCampaign":
		return ev.UTMCampaign
	case "utmContent":
		return ev.UTMContent
	case "utmTerm":
		return ev.UTMTerm
	default:
		return ""
	}
}

func (m *MemStore) entryExitVisitMapLocked(websiteID uuid.UUID, startAt, endAt time.Time, isExit bool) map[uuid.UUID]store.EventEnvelope {
	best := make(map[uuid.UUID]store.EventEnvelope)
	for _, ev := range m.events {
		if ev.WebsiteID != websiteID || ev.EventType == 2 || ev.EventType == 5 {
			continue
		}
		if ev.CreatedAt.Before(startAt) || ev.CreatedAt.After(endAt) {
			continue
		}
		cur, ok := best[ev.VisitID]
		if !ok {
			best[ev.VisitID] = ev
			continue
		}
		if isExit {
			if ev.CreatedAt.After(cur.CreatedAt) {
				best[ev.VisitID] = ev
			}
		} else {
			if ev.CreatedAt.Before(cur.CreatedAt) {
				best[ev.VisitID] = ev
			}
		}
	}
	return best
}

func (m *MemStore) GetMetrics(ctx context.Context, metricType string, filter store.AnalyticsFilter) ([]domain.MetricRow, error) {
	if !store.IsValidMetricType(metricType) {
		return nil, fmt.Errorf("%w: unsupported metric type %q", domain.ErrValidation, metricType)
	}

	m.mu.RLock()
	defer m.mu.RUnlock()

	if metricType == "event" {
		filter.ExcludeBounce = false
	}
	pf, err := m.prepareAnalyticsLocked(ctx, filter)
	if err != nil {
		return nil, err
	}
	limit, offset := normalizeMemMetricLimitOffset(pf.filter.Limit, pf.filter.Offset)
	searchLower := strings.ToLower(pf.filter.Search)

	if metricType == "channel" {
		type rankedEvent struct {
			raw       string
			createdAt time.Time
			eventID   uuid.UUID
		}
		bestByVisit := make(map[memVisitKey]rankedEvent)
		for _, ev := range m.events {
			if ev.EventType == 2 {
				continue
			}
			if _, ok := m.eventMatchesLocked(pf, ev); !ok {
				continue
			}
			raw := classifyChannelRaw(ev.ReferrerDomain, ev.URLQuery, ev.UTMMedium, ev.UTMSource, ev.Hostname)
			vk := memVisitKey{sessionID: ev.SessionID, visitID: ev.VisitID}
			cand := rankedEvent{raw: raw, createdAt: ev.CreatedAt, eventID: ev.EventID}
			cur, exists := bestByVisit[vk]
			if !exists {
				bestByVisit[vk] = cand
				continue
			}
			candRank, curRank := 1, 1
			if cand.raw != "" {
				candRank = 0
			}
			if cur.raw != "" {
				curRank = 0
			}
			if candRank < curRank ||
				(candRank == curRank && (cand.createdAt.Before(cur.createdAt) ||
					(cand.createdAt.Equal(cur.createdAt) && cand.eventID.String() < cur.eventID.String()))) {
				bestByVisit[vk] = cand
			}
		}

		sessionsByChan := make(map[string]map[uuid.UUID]struct{})
		for vk, chosen := range bestByVisit {
			ch := chosen.raw
			if ch == "" {
				ch = "direct"
			}
			if searchLower != "" && !strings.Contains(strings.ToLower(ch), searchLower) {
				continue
			}
			if sessionsByChan[ch] == nil {
				sessionsByChan[ch] = make(map[uuid.UUID]struct{})
			}
			sessionsByChan[ch][vk.sessionID] = struct{}{}
		}
		rows := make([]domain.MetricRow, 0, len(sessionsByChan))
		for ch, sess := range sessionsByChan {
			rows = append(rows, domain.MetricRow{X: ch, Y: int64(len(sess))})
		}
		return sortAndPaginateMetricRows(rows, limit, offset), nil
	}

	if metricType == "event" {
		counts := make(map[string]int64)
		for _, ev := range m.events {
			if ev.EventType != 2 || ev.EventName == "" {
				continue
			}
			if _, ok := m.eventMatchesLocked(pf, ev); !ok {
				continue
			}
			if searchLower != "" && !strings.Contains(strings.ToLower(ev.EventName), searchLower) {
				continue
			}
			counts[ev.EventName]++
		}
		rows := make([]domain.MetricRow, 0, len(counts))
		for name, c := range counts {
			rows = append(rows, domain.MetricRow{X: name, Y: c})
		}
		return sortAndPaginateMetricRows(rows, limit, offset), nil
	}

	if store.IsSessionMetric(metricType) {
		includeCountry := metricType == "city" || metricType == "region"
		type groupKey struct {
			x       string
			country string
		}
		grouped := make(map[groupKey]map[uuid.UUID]struct{})
		for _, ev := range m.events {
			if ev.EventType == 2 {
				continue
			}
			sess, ok := m.eventMatchesLocked(pf, ev)
			if !ok {
				continue
			}
			if sess.SessionID == uuid.Nil {
				continue
			}
			val := memEventOrSessionField(metricType, ev, sess)
			if val == "" {
				continue
			}
			if searchLower != "" && !strings.Contains(strings.ToLower(val), searchLower) {
				continue
			}
			gk := groupKey{x: val}
			if includeCountry {
				gk.country = strings.TrimSpace(sess.Country)
			}
			if grouped[gk] == nil {
				grouped[gk] = make(map[uuid.UUID]struct{})
			}
			grouped[gk][ev.SessionID] = struct{}{}
		}
		rows := make([]domain.MetricRow, 0, len(grouped))
		for gk, sessSet := range grouped {
			rows = append(rows, domain.MetricRow{X: gk.x, Y: int64(len(sessSet)), Country: gk.country})
		}
		return sortAndPaginateMetricRows(rows, limit, offset), nil
	}

	// Pageview event metric
	var entryExit map[uuid.UUID]store.EventEnvelope
	if metricType == "entry" || metricType == "exit" {
		entryExit = m.entryExitVisitMapLocked(pf.filter.WebsiteID, pf.filter.StartAt, pf.filter.EndAt, metricType == "exit")
	}

	grouped := make(map[string]map[uuid.UUID]struct{})
	for _, ev := range m.events {
		if ev.EventType == 2 {
			continue
		}
		if _, ok := m.eventMatchesLocked(pf, ev); !ok {
			continue
		}
		var val string
		switch metricType {
		case "entry", "exit":
			picked, ok := entryExit[ev.VisitID]
			if !ok {
				continue
			}
			val = picked.URLPath
		case "referrer":
			if ev.ReferrerDomain == "" || ev.ReferrerDomain == memStripWWW(ev.Hostname) {
				continue
			}
			val = ev.ReferrerDomain
		case "domain":
			if ev.ReferrerDomain == "" || ev.ReferrerDomain == memStripWWW(ev.Hostname) {
				continue
			}
			val = store.GroupDomain(ev.ReferrerDomain)
		default:
			val = memEventMetricValue(metricType, ev)
		}
		if val == "" {
			continue
		}
		if searchLower != "" && !strings.Contains(strings.ToLower(val), searchLower) {
			continue
		}
		if grouped[val] == nil {
			grouped[val] = make(map[uuid.UUID]struct{})
		}
		grouped[val][ev.SessionID] = struct{}{}
	}
	rows := make([]domain.MetricRow, 0, len(grouped))
	for val, sessSet := range grouped {
		rows = append(rows, domain.MetricRow{X: val, Y: int64(len(sessSet))})
	}
	return sortAndPaginateMetricRows(rows, limit, offset), nil
}

func sortAndPaginateMetricRows(rows []domain.MetricRow, limit, offset int) []domain.MetricRow {
	sort.Slice(rows, func(i, j int) bool {
		if rows[i].Y != rows[j].Y {
			return rows[i].Y > rows[j].Y
		}
		if rows[i].X != rows[j].X {
			return rows[i].X < rows[j].X
		}
		return rows[i].Country < rows[j].Country
	})
	if offset >= len(rows) {
		return []domain.MetricRow{}
	}
	end := min(offset+limit, len(rows))
	return rows[offset:end]
}

func (m *MemStore) GetExpandedMetrics(ctx context.Context, metricType string, filter store.AnalyticsFilter) ([]domain.ExpandedMetricRow, error) {
	if !store.IsValidMetricType(metricType) {
		return nil, fmt.Errorf("%w: unsupported metric type %q", domain.ErrValidation, metricType)
	}

	m.mu.RLock()
	defer m.mu.RUnlock()

	if metricType == "event" {
		filter.ExcludeBounce = false
	}
	pf, err := m.prepareAnalyticsLocked(ctx, filter)
	if err != nil {
		return nil, err
	}
	limit, offset := normalizeMemMetricLimitOffset(pf.filter.Limit, pf.filter.Offset)
	searchLower := strings.ToLower(pf.filter.Search)

	type visitAgg struct {
		c              int64
		minTime        time.Time
		maxTime        time.Time
		hasCustomEvent bool
	}

	if metricType == "channel" {
		type rankedEvent struct {
			raw       string
			createdAt time.Time
			eventID   uuid.UUID
		}
		bestByVisit := make(map[memVisitKey]rankedEvent)
		visitStats := make(map[memVisitKey]*visitAgg)
		for _, ev := range m.events {
			if _, ok := m.eventMatchesLocked(pf, ev); !ok {
				continue
			}
			vk := memVisitKey{sessionID: ev.SessionID, visitID: ev.VisitID}
			agg, exists := visitStats[vk]
			if !exists {
				agg = &visitAgg{minTime: ev.CreatedAt, maxTime: ev.CreatedAt}
				visitStats[vk] = agg
			} else {
				if ev.CreatedAt.Before(agg.minTime) {
					agg.minTime = ev.CreatedAt
				}
				if ev.CreatedAt.After(agg.maxTime) {
					agg.maxTime = ev.CreatedAt
				}
			}
			if ev.EventType == 2 {
				agg.hasCustomEvent = true
				continue
			}
			agg.c++

			raw := classifyChannelRaw(ev.ReferrerDomain, ev.URLQuery, ev.UTMMedium, ev.UTMSource, ev.Hostname)
			cand := rankedEvent{raw: raw, createdAt: ev.CreatedAt, eventID: ev.EventID}
			cur, hasCur := bestByVisit[vk]
			if !hasCur {
				bestByVisit[vk] = cand
				continue
			}
			candRank, curRank := 1, 1
			if cand.raw != "" {
				candRank = 0
			}
			if cur.raw != "" {
				curRank = 0
			}
			if candRank < curRank ||
				(candRank == curRank && (cand.createdAt.Before(cur.createdAt) ||
					(cand.createdAt.Equal(cur.createdAt) && cand.eventID.String() < cur.eventID.String()))) {
				bestByVisit[vk] = cand
			}
		}

		type metricAgg struct {
			pageviews int64
			visitors  map[uuid.UUID]struct{}
			visits    map[uuid.UUID]struct{}
			bounces   int64
			totalTime int64
		}
		byChan := make(map[string]*metricAgg)
		for vk, agg := range visitStats {
			if agg.c == 0 {
				continue
			}
			chosen, ok := bestByVisit[vk]
			if !ok {
				continue
			}
			ch := chosen.raw
			if ch == "" {
				ch = "direct"
			}
			if searchLower != "" && !strings.Contains(strings.ToLower(ch), searchLower) {
				continue
			}
			ma := byChan[ch]
			if ma == nil {
				ma = &metricAgg{visitors: make(map[uuid.UUID]struct{}), visits: make(map[uuid.UUID]struct{})}
				byChan[ch] = ma
			}
			ma.pageviews += agg.c
			ma.visitors[vk.sessionID] = struct{}{}
			ma.visits[vk.visitID] = struct{}{}
			if !pf.filter.ExcludeBounce && agg.c == 1 && !agg.hasCustomEvent {
				ma.bounces++
			}
			ma.totalTime += int64(math.Floor(agg.maxTime.Sub(agg.minTime).Seconds()))
		}
		rows := make([]domain.ExpandedMetricRow, 0, len(byChan))
		for ch, ma := range byChan {
			rows = append(rows, domain.ExpandedMetricRow{
				Name:      ch,
				Pageviews: ma.pageviews,
				Visitors:  int64(len(ma.visitors)),
				Visits:    int64(len(ma.visits)),
				Bounces:   ma.bounces,
				TotalTime: ma.totalTime,
			})
		}
		return sortAndPaginateExpandedRows(rows, limit, offset), nil
	}

	if metricType == "event" {
		type key struct {
			name      string
			sessionID uuid.UUID
			visitID   uuid.UUID
		}
		groups := make(map[key]*visitAgg)
		for _, ev := range m.events {
			if ev.EventType != 2 || ev.EventName == "" {
				continue
			}
			if _, ok := m.eventMatchesLocked(pf, ev); !ok {
				continue
			}
			if searchLower != "" && !strings.Contains(strings.ToLower(ev.EventName), searchLower) {
				continue
			}
			k := key{name: ev.EventName, sessionID: ev.SessionID, visitID: ev.VisitID}
			agg, exists := groups[k]
			if !exists {
				groups[k] = &visitAgg{c: 1, minTime: ev.CreatedAt, maxTime: ev.CreatedAt}
			} else {
				agg.c++
				if ev.CreatedAt.Before(agg.minTime) {
					agg.minTime = ev.CreatedAt
				}
				if ev.CreatedAt.After(agg.maxTime) {
					agg.maxTime = ev.CreatedAt
				}
			}
		}
		type metricAgg struct {
			pageviews int64
			visitors  map[uuid.UUID]struct{}
			visits    map[uuid.UUID]struct{}
			bounces   int64
			totalTime int64
		}
		byName := make(map[string]*metricAgg)
		for k, agg := range groups {
			ma := byName[k.name]
			if ma == nil {
				ma = &metricAgg{visitors: make(map[uuid.UUID]struct{}), visits: make(map[uuid.UUID]struct{})}
				byName[k.name] = ma
			}
			ma.pageviews += agg.c
			ma.visitors[k.sessionID] = struct{}{}
			ma.visits[k.visitID] = struct{}{}
			if agg.c == 1 {
				ma.bounces++
			}
			ma.totalTime += int64(math.Floor(agg.maxTime.Sub(agg.minTime).Seconds()))
		}
		rows := make([]domain.ExpandedMetricRow, 0, len(byName))
		for name, ma := range byName {
			rows = append(rows, domain.ExpandedMetricRow{
				Name:      name,
				Pageviews: ma.pageviews,
				Visitors:  int64(len(ma.visitors)),
				Visits:    int64(len(ma.visits)),
				Bounces:   ma.bounces,
				TotalTime: ma.totalTime,
			})
		}
		return sortAndPaginateExpandedRows(rows, limit, offset), nil
	}

	if store.IsSessionMetric(metricType) {
		includeCountry := metricType == "city" || metricType == "region"
		type groupKey struct {
			name      string
			country   string
			sessionID uuid.UUID
			visitID   uuid.UUID
		}
		groups := make(map[groupKey]*visitAgg)
		for _, ev := range m.events {
			sess, ok := m.eventMatchesLocked(pf, ev)
			if !ok || sess.SessionID == uuid.Nil {
				continue
			}
			val := memEventOrSessionField(metricType, ev, sess)
			if val == "" {
				continue
			}
			if searchLower != "" && !strings.Contains(strings.ToLower(val), searchLower) {
				continue
			}
			gk := groupKey{name: val, sessionID: ev.SessionID, visitID: ev.VisitID}
			if includeCountry {
				gk.country = strings.TrimSpace(sess.Country)
			}
			agg, exists := groups[gk]
			if !exists {
				agg = &visitAgg{minTime: ev.CreatedAt, maxTime: ev.CreatedAt}
				groups[gk] = agg
			} else {
				if ev.CreatedAt.Before(agg.minTime) {
					agg.minTime = ev.CreatedAt
				}
				if ev.CreatedAt.After(agg.maxTime) {
					agg.maxTime = ev.CreatedAt
				}
			}
			if ev.EventType == 2 {
				agg.hasCustomEvent = true
			} else {
				agg.c++
			}
		}

		type outKey struct {
			name    string
			country string
		}
		type metricAgg struct {
			pageviews int64
			visitors  map[uuid.UUID]struct{}
			visits    map[uuid.UUID]struct{}
			bounces   int64
			totalTime int64
		}
		byOut := make(map[outKey]*metricAgg)
		for gk, agg := range groups {
			if agg.c == 0 {
				continue
			}
			okKey := outKey{name: gk.name, country: gk.country}
			ma := byOut[okKey]
			if ma == nil {
				ma = &metricAgg{visitors: make(map[uuid.UUID]struct{}), visits: make(map[uuid.UUID]struct{})}
				byOut[okKey] = ma
			}
			ma.pageviews += agg.c
			ma.visitors[gk.sessionID] = struct{}{}
			ma.visits[gk.visitID] = struct{}{}
			if !pf.filter.ExcludeBounce && agg.c == 1 && !agg.hasCustomEvent {
				ma.bounces++
			}
			ma.totalTime += int64(math.Floor(agg.maxTime.Sub(agg.minTime).Seconds()))
		}
		rows := make([]domain.ExpandedMetricRow, 0, len(byOut))
		for okKey, ma := range byOut {
			rows = append(rows, domain.ExpandedMetricRow{
				Name:      okKey.name,
				Country:   okKey.country,
				Pageviews: ma.pageviews,
				Visitors:  int64(len(ma.visitors)),
				Visits:    int64(len(ma.visits)),
				Bounces:   ma.bounces,
				TotalTime: ma.totalTime,
			})
		}
		return sortAndPaginateExpandedRows(rows, limit, offset), nil
	}

	// Pageview expanded metrics
	var entryExit map[uuid.UUID]store.EventEnvelope
	if metricType == "entry" || metricType == "exit" {
		entryExit = m.entryExitVisitMapLocked(pf.filter.WebsiteID, pf.filter.StartAt, pf.filter.EndAt, metricType == "exit")
	}
	visitStats := make(map[memVisitKey]*visitAgg)
	dimCounts := make(map[string]map[memVisitKey]int64)
	for _, ev := range m.events {
		if _, ok := m.eventMatchesLocked(pf, ev); !ok {
			continue
		}
		vk := memVisitKey{sessionID: ev.SessionID, visitID: ev.VisitID}
		vagg, exists := visitStats[vk]
		if !exists {
			vagg = &visitAgg{minTime: ev.CreatedAt, maxTime: ev.CreatedAt}
			visitStats[vk] = vagg
		} else {
			if ev.CreatedAt.Before(vagg.minTime) {
				vagg.minTime = ev.CreatedAt
			}
			if ev.CreatedAt.After(vagg.maxTime) {
				vagg.maxTime = ev.CreatedAt
			}
		}
		if ev.EventType == 2 {
			vagg.hasCustomEvent = true
			continue
		}
		vagg.c++

		var name string
		switch metricType {
		case "entry", "exit":
			picked, ok := entryExit[ev.VisitID]
			if !ok || !ev.CreatedAt.Equal(picked.CreatedAt) {
				continue
			}
			name = ev.URLPath
		case "referrer":
			if ev.ReferrerDomain == "" || ev.ReferrerDomain == memStripWWW(ev.Hostname) {
				continue
			}
			name = ev.ReferrerDomain
		case "domain":
			if ev.ReferrerDomain == "" || ev.ReferrerDomain == memStripWWW(ev.Hostname) {
				continue
			}
			name = store.GroupDomain(ev.ReferrerDomain)
		default:
			name = memEventMetricValue(metricType, ev)
		}
		if name == "" {
			continue
		}
		if searchLower != "" && !strings.Contains(strings.ToLower(name), searchLower) {
			continue
		}
		if dimCounts[name] == nil {
			dimCounts[name] = make(map[memVisitKey]int64)
		}
		dimCounts[name][vk]++
	}
	rows := make([]domain.ExpandedMetricRow, 0, len(dimCounts))
	for name, perVisit := range dimCounts {
		var pageviews, bounces, totalTime int64
		visitors := make(map[uuid.UUID]struct{})
		visits := make(map[uuid.UUID]struct{})
		for vk, dimC := range perVisit {
			v, ok := visitStats[vk]
			if !ok || v.c == 0 {
				continue
			}
			pageviews += dimC
			visitors[vk.sessionID] = struct{}{}
			visits[vk.visitID] = struct{}{}
			if !pf.filter.ExcludeBounce && v.c == 1 && !v.hasCustomEvent {
				bounces++
			}
			totalTime += int64(math.Floor(v.maxTime.Sub(v.minTime).Seconds()))
		}
		if len(visits) == 0 {
			continue
		}
		rows = append(rows, domain.ExpandedMetricRow{
			Name:      name,
			Pageviews: pageviews,
			Visitors:  int64(len(visitors)),
			Visits:    int64(len(visits)),
			Bounces:   bounces,
			TotalTime: totalTime,
		})
	}
	return sortAndPaginateExpandedRows(rows, limit, offset), nil
}

func sortAndPaginateExpandedRows(rows []domain.ExpandedMetricRow, limit, offset int) []domain.ExpandedMetricRow {
	sort.Slice(rows, func(i, j int) bool {
		if rows[i].Visitors != rows[j].Visitors {
			return rows[i].Visitors > rows[j].Visitors
		}
		if rows[i].Visits != rows[j].Visits {
			return rows[i].Visits > rows[j].Visits
		}
		if rows[i].Name != rows[j].Name {
			return rows[i].Name < rows[j].Name
		}
		return rows[i].Country < rows[j].Country
	})
	if offset >= len(rows) {
		return []domain.ExpandedMetricRow{}
	}
	end := min(offset+limit, len(rows))
	return rows[offset:end]
}

func (m *MemStore) GetValues(ctx context.Context, field string, filter store.AnalyticsFilter) ([]domain.ValueRow, error) {
	if !store.IsValidValueField(field) {
		return nil, fmt.Errorf("%w: invalid value field %q", domain.ErrValidation, field)
	}

	m.mu.RLock()
	defer m.mu.RUnlock()

	pf, err := m.prepareAnalyticsLocked(ctx, filter)
	if err != nil {
		return nil, err
	}

	var searchTerms []string
	if pf.filter.Search != "" {
		if strings.Contains(pf.filter.Search, ",") {
			parts := strings.Split(pf.filter.Search, ",")
			if len(parts) > 5 {
				parts = parts[:5]
			}
			for _, p := range parts {
				searchTerms = append(searchTerms, strings.ToLower(p))
			}
		} else {
			searchTerms = []string{strings.ToLower(pf.filter.Search)}
		}
	}
	matchesSearch := func(val string) bool {
		if len(searchTerms) == 0 {
			return true
		}
		lv := strings.ToLower(val)
		for _, term := range searchTerms {
			if strings.Contains(lv, term) {
				return true
			}
		}
		return false
	}

	counts := make(map[string]int64)
	if store.IsSessionMetric(field) {
		sessSeen := make(map[string]map[uuid.UUID]struct{})
		for _, ev := range m.events {
			sess, ok := m.eventMatchesLocked(pf, ev)
			if !ok || sess.SessionID == uuid.Nil {
				continue
			}
			var val string
			switch field {
			case "country":
				val = strings.TrimSpace(sess.Country)
			case "language":
				val = memLeft2Lower(sess.Language)
			default:
				val = memEventOrSessionField(field, store.EventEnvelope{}, sess)
			}
			if val == "" || !matchesSearch(val) {
				continue
			}
			if sessSeen[val] == nil {
				sessSeen[val] = make(map[uuid.UUID]struct{})
			}
			sessSeen[val][ev.SessionID] = struct{}{}
		}
		for val, sids := range sessSeen {
			counts[val] = int64(len(sids))
		}
	} else {
		for _, ev := range m.events {
			if field == "event" && ev.EventType != 2 {
				continue
			}
			if _, ok := m.eventMatchesLocked(pf, ev); !ok {
				continue
			}
			if field == "referrer" && (ev.ReferrerDomain == "" || ev.ReferrerDomain == memStripWWW(ev.Hostname)) {
				continue
			}
			val := memEventMetricValue(field, ev)
			if val == "" || !matchesSearch(val) {
				continue
			}
			counts[val]++
		}
	}

	out := make([]domain.ValueRow, 0, len(counts))
	for v, c := range counts {
		out = append(out, domain.ValueRow{Value: v, Count: c})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Count != out[j].Count {
			return out[i].Count > out[j].Count
		}
		return out[i].Value < out[j].Value
	})
	if len(out) > 10 {
		out = out[:10]
	}
	return out, nil
}

func (m *MemStore) GetActiveVisitors(_ context.Context, websiteID uuid.UUID, since time.Time) (int64, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	if since.IsZero() {
		since = time.Now().UTC().Add(-5 * time.Minute)
	}
	sessions := make(map[uuid.UUID]struct{})
	for _, ev := range m.events {
		if ev.WebsiteID == websiteID && ev.EventType != 5 && !ev.CreatedAt.Before(since) {
			sessions[ev.SessionID] = struct{}{}
		}
	}
	return int64(len(sessions)), nil
}

func (m *MemStore) GetDateRange(_ context.Context, websiteID uuid.UUID) (domain.DateRange, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	minBound := time.Date(2000, 1, 1, 0, 0, 0, 0, time.UTC)
	var minT, maxT time.Time
	found := false
	for _, ev := range m.events {
		if ev.WebsiteID != websiteID || ev.CreatedAt.Before(minBound) {
			continue
		}
		if !found {
			minT, maxT = ev.CreatedAt, ev.CreatedAt
			found = true
			continue
		}
		if ev.CreatedAt.Before(minT) {
			minT = ev.CreatedAt
		}
		if ev.CreatedAt.After(maxT) {
			maxT = ev.CreatedAt
		}
	}
	if !found {
		return domain.DateRange{}, nil
	}
	return domain.DateRange{StartDate: &minT, EndDate: &maxT}, nil
}

func (m *MemStore) GetRealtimeActivity(ctx context.Context, filter store.AnalyticsFilter) (domain.RealtimeData, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	if filter.StartAt.IsZero() || filter.EndAt.IsZero() {
		now := time.Now().UTC()
		filter.EndAt = now
		filter.StartAt = now.Add(-30 * time.Minute).Truncate(time.Minute)
	}
	if filter.Unit == "" {
		filter.Unit = store.UnitMinute
	}

	pf, err := m.prepareAnalyticsLocked(ctx, filter)
	if err != nil {
		return domain.RealtimeData{}, err
	}
	if _, err := formatMemSeriesBucket(time.Now().UTC(), pf.loc, pf.filter.Unit); err != nil {
		return domain.RealtimeData{}, err
	}

	type rtMatched struct {
		ev        domain.RealtimeEvent
		eventType int16
	}
	var matched []rtMatched
	for _, ev := range m.events {
		sess, ok := m.eventMatchesLocked(pf, ev)
		if !ok {
			continue
		}
		matched = append(matched, rtMatched{
			ev: domain.RealtimeEvent{
				SessionID:      ev.SessionID,
				EventName:      ev.EventName,
				CreatedAt:      ev.CreatedAt,
				Browser:        sess.Browser,
				OS:             sess.OS,
				Device:         sess.Device,
				Country:        strings.TrimSpace(sess.Country),
				URLPath:        ev.URLPath,
				ReferrerDomain: ev.ReferrerDomain,
				Hostname:       ev.Hostname,
			},
			eventType: ev.EventType,
		})
	}
	sort.Slice(matched, func(i, j int) bool {
		return matched[i].ev.CreatedAt.After(matched[j].ev.CreatedAt)
	})

	viewsSeries, visitorsSeries, err := m.querySeriesLocked(pf, pf.filter.Unit)
	if err != nil {
		return domain.RealtimeData{}, err
	}

	countries := make(map[string]int64)
	urls := make(map[string]int64)
	referrers := make(map[string]int64)
	allSessions := make(map[uuid.UUID]struct{})
	var totalViews, totalEvents int64

	for _, item := range matched {
		ev := item.ev
		if _, seen := allSessions[ev.SessionID]; !seen {
			allSessions[ev.SessionID] = struct{}{}
			if ev.Country != "" {
				countries[ev.Country]++
			}
		}
		if ev.URLPath != "" {
			urls[ev.URLPath]++
		}
		if ev.ReferrerDomain != "" {
			referrers[ev.ReferrerDomain]++
		}
		if item.eventType != 2 {
			totalViews++
		}
		if item.eventType == 2 || ev.EventName != "" {
			totalEvents++
		}
	}
	totalVisitors := int64(len(allSessions))

	feedMatched := matched
	if len(feedMatched) > 100 {
		feedMatched = feedMatched[:100]
	}
	events := make([]domain.RealtimeEvent, 0, len(feedMatched)*2)
	seenFeedSessions := make(map[uuid.UUID]struct{})

	for i := len(feedMatched) - 1; i >= 0; i-- {
		ev := feedMatched[i].ev
		if _, seen := seenFeedSessions[ev.SessionID]; !seen {
			seenFeedSessions[ev.SessionID] = struct{}{}
			sessionEv := ev
			sessionEv.Type = "session"
			events = append(events, sessionEv)
		}
		evCopy := ev
		if evCopy.EventName != "" {
			evCopy.Type = "event"
		} else {
			evCopy.Type = "pageview"
		}
		events = append(events, evCopy)
	}

	for i, j := 0, len(events)-1; i < j; i, j = i+1, j-1 {
		events[i], events[j] = events[j], events[i]
	}
	if len(events) > 100 {
		events = events[:100]
	}

	return domain.RealtimeData{
		Countries: countries,
		URLs:      urls,
		Referrers: referrers,
		Events:    events,
		Series: domain.RealtimeSeries{
			Views:    viewsSeries,
			Visitors: visitorsSeries,
		},
		Totals: domain.RealtimeTotals{
			Views:     totalViews,
			Visitors:  totalVisitors,
			Events:    totalEvents,
			Countries: int64(len(countries)),
		},
		Timestamp: time.Now().UnixMilli(),
	}, nil
}

var validFilterFields = map[string]bool{
	"path":        true,
	"entry":       true,
	"exit":        true,
	"referrer":    true,
	"domain":      true,
	"hostname":    true,
	"title":       true,
	"query":       true,
	"event":       true,
	"tag":         true,
	"utmSource":   true,
	"utmMedium":   true,
	"utmCampaign": true,
	"utmContent":  true,
	"utmTerm":     true,
	"eventType":   true,
	"browser":     true,
	"os":          true,
	"device":      true,
	"screen":      true,
	"language":    true,
	"country":     true,
	"region":      true,
	"city":        true,
	"distinctId":  true,
}

func isValidFilterField(field string) bool {
	return validFilterFields[field]
}

// --- EventSessionStore implementation ---

const (
	memDefaultPageSize = 20
	memMaxPage         = 100000
	memMaxPageSize     = 10000
)

func normalizeMemPagePagination(page, pageSize int) (limit, offset int) {
	if page <= 0 {
		page = 1
	} else if page > memMaxPage {
		page = memMaxPage
	}
	if pageSize <= 0 {
		pageSize = memDefaultPageSize
	} else if pageSize > memMaxPageSize {
		pageSize = memMaxPageSize
	}
	return pageSize, (page - 1) * pageSize
}

func formatMemNumber(v float64) string {
	if v == 0 {
		v = 0
	}
	return strconv.FormatFloat(v, 'f', -1, 64)
}

func formatMemDataValue(p store.DataProperty) string {
	switch p.DataType {
	case store.DataTypeNumber:
		if p.StringValue != nil && *p.StringValue != "" {
			return strings.ReplaceAll(*p.StringValue, ".0000", "")
		}
		if p.NumberValue != nil {
			return formatMemNumber(*p.NumberValue)
		}
		return ""
	case store.DataTypeDate:
		if p.DateValue != nil {
			return p.DateValue.UTC().Truncate(time.Hour).Format("2006-01-02T15:00:00Z")
		}
		return ""
	default:
		if p.StringValue != nil {
			return *p.StringValue
		}
		return ""
	}
}

func formatMemPivotValue(p store.DataProperty, loc *time.Location) string {
	switch p.DataType {
	case store.DataTypeNumber:
		if p.NumberValue != nil {
			return formatMemNumber(*p.NumberValue)
		}
		if p.StringValue != nil {
			return strings.ReplaceAll(*p.StringValue, ".0000", "")
		}
		return ""
	case store.DataTypeDate:
		if p.DateValue != nil {
			return p.DateValue.In(loc).Format("2006-01-02T15:04:05Z")
		}
		return ""
	default:
		if p.StringValue != nil {
			return *p.StringValue
		}
		return ""
	}
}

func parseMemJSONArray(raw *string) []string {
	if raw == nil {
		return nil
	}
	trimmed := strings.TrimSpace(*raw)
	if len(trimmed) < 2 || trimmed[0] != '[' || trimmed[len(trimmed)-1] != ']' {
		return nil
	}
	var arr []string
	if err := json.Unmarshal([]byte(trimmed), &arr); err == nil {
		return arr
	}
	var anyArr []any
	if err := json.Unmarshal([]byte(trimmed), &anyArr); err != nil {
		return nil
	}
	out := make([]string, 0, len(anyArr))
	for _, item := range anyArr {
		out = append(out, fmt.Sprint(item))
	}
	return out
}

func validateMemNumericMetric(metric string) (string, error) {
	switch metric {
	case "", "sum":
		return "sum", nil
	case "avg", "count":
		return metric, nil
	default:
		return "", fmt.Errorf("%w: unsupported numeric metric %q", domain.ErrValidation, metric)
	}
}

func resolveMemSeriesUnit(pf memPreparedFilter) (string, error) {
	unit := pf.filter.Unit
	if unit == "" {
		unit = store.UnitDay
	}
	if _, err := formatMemSeriesBucket(time.Now().UTC(), pf.loc, unit); err != nil {
		return "", err
	}
	return unit, nil
}

func (m *MemStore) prepareMemPivotLocked(
	ctx context.Context,
	filter store.AnalyticsFilter,
	pq store.PivotQuery,
	defaultScope string,
) (memPreparedFilter, error) {
	filter.ExcludeBounce = false
	if len(pq.PropertyFilters) > 0 {
		merged := make([]store.PropertyFilterPredicate, 0, len(filter.PropertyFilters)+len(pq.PropertyFilters))
		merged = append(merged, filter.PropertyFilters...)
		for _, pf := range pq.PropertyFilters {
			if pf.Scope == "" {
				pf.Scope = defaultScope
			}
			merged = append(merged, pf)
		}
		filter.PropertyFilters = merged
	}
	return m.prepareAnalyticsLocked(ctx, filter)
}

func computeMemNumericStats(vals []float64) domain.NumericStats {
	if len(vals) == 0 {
		return domain.NumericStats{}
	}
	sorted := slices.Clone(vals)
	sort.Float64s(sorted)
	var sum float64
	for _, v := range sorted {
		sum += v
	}
	n := len(sorted)
	pos := 0.5 * float64(n-1)
	lo := int(math.Floor(pos))
	hi := int(math.Ceil(pos))
	frac := pos - float64(lo)
	median := sorted[lo] + frac*(sorted[hi]-sorted[lo])
	return domain.NumericStats{
		Total:   sum,
		Average: sum / float64(n),
		Median:  median,
		Max:     sorted[n-1],
		Min:     sorted[0],
	}
}

func sortMemPivotSeries(pts []domain.PivotSeriesPoint) []domain.PivotSeriesPoint {
	sort.Slice(pts, func(i, j int) bool {
		if pts[i].T != pts[j].T {
			return pts[i].T < pts[j].T
		}
		return pts[i].X < pts[j].X
	})
	return pts
}

func (m *MemStore) filteredSessionIDsLocked(pf memPreparedFilter) map[uuid.UUID]struct{} {
	out := make(map[uuid.UUID]struct{})
	for _, ev := range m.events {
		if _, ok := m.eventMatchesLocked(pf, ev); ok {
			out[ev.SessionID] = struct{}{}
		}
	}
	return out
}

func sortedEventPropsCopy(props []store.DataProperty) []store.DataProperty {
	out := cloneDataProperties(props)
	sort.Slice(out, func(i, j int) bool {
		return out[i].Key < out[j].Key
	})
	return out
}

func (m *MemStore) ListWebsiteEvents(
	ctx context.Context,
	f store.AnalyticsFilter,
	page, pageSize, maxResults int,
) ([]domain.WebsiteEventRow, int, bool, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	pf, err := m.prepareAnalyticsLocked(ctx, f)
	if err != nil {
		return nil, 0, false, err
	}
	limit, offset := normalizeMemPagePagination(page, pageSize)
	search := strings.ToLower(strings.TrimSpace(pf.filter.Search))

	var matched []store.EventEnvelope
	for _, ev := range m.events {
		if _, ok := m.eventMatchesLocked(pf, ev); !ok {
			continue
		}
		if search != "" {
			matchEvent := ev.EventType == 2 && strings.Contains(strings.ToLower(ev.EventName), search)
			matchPath := ev.EventType == 1 && strings.Contains(strings.ToLower(ev.URLPath), search)
			if !matchEvent && !matchPath {
				continue
			}
		}
		matched = append(matched, ev)
	}

	total := len(matched)
	isCapped := maxResults > 0 && total > maxResults
	if maxResults > 0 && total > maxResults {
		total = maxResults
	}
	if total == 0 {
		return []domain.WebsiteEventRow{}, 0, isCapped, nil
	}

	sort.Slice(matched, func(i, j int) bool {
		if !matched[i].CreatedAt.Equal(matched[j].CreatedAt) {
			return matched[i].CreatedAt.After(matched[j].CreatedAt)
		}
		return matched[i].EventID.String() > matched[j].EventID.String()
	})

	if offset >= total {
		return []domain.WebsiteEventRow{}, total, isCapped, nil
	}
	end := min(offset+limit, total)
	out := make([]domain.WebsiteEventRow, 0, end-offset)
	for _, ev := range matched[offset:end] {
		sess, hasSess := m.analyticsSessions[ev.SessionID]
		if !hasSess || sess.WebsiteID != ev.WebsiteID {
			sess = MemSession{}
		}
		out = append(out, domain.WebsiteEventRow{
			ID:             ev.EventID,
			WebsiteID:      ev.WebsiteID,
			SessionID:      ev.SessionID,
			VisitID:        ev.VisitID,
			CreatedAt:      ev.CreatedAt,
			Hostname:       ev.Hostname,
			URLPath:        ev.URLPath,
			URLQuery:       ev.URLQuery,
			ReferrerPath:   ev.ReferrerPath,
			ReferrerQuery:  ev.ReferrerQuery,
			ReferrerDomain: ev.ReferrerDomain,
			Country:        strings.TrimSpace(sess.Country),
			City:           sess.City,
			Device:         sess.Device,
			OS:             sess.OS,
			Browser:        sess.Browser,
			PageTitle:      ev.PageTitle,
			EventName:      ev.EventName,
			EventType:      ev.EventType,
			HasData:        len(m.eventData[ev.EventID]) > 0,
		})
	}
	return out, total, isCapped, nil
}

func (m *MemStore) GetEventsSeries(ctx context.Context, f store.AnalyticsFilter) ([]domain.EventSeriesPoint, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	f.ExcludeBounce = false
	pf, err := m.prepareAnalyticsLocked(ctx, f)
	if err != nil {
		return nil, err
	}
	unit, err := resolveMemSeriesUnit(pf)
	if err != nil {
		return nil, err
	}

	var allowedNames map[string]bool
	if pf.filter.Limit > 0 {
		rawCounts := make(map[string]int64)
		for _, ev := range m.events {
			if ev.WebsiteID != pf.filter.WebsiteID || ev.EventType != 2 || ev.CreatedAt.Before(pf.filter.StartAt) || ev.CreatedAt.After(pf.filter.EndAt) {
				continue
			}
			rawCounts[ev.EventName]++
		}
		type nameCount struct {
			name string
			cnt  int64
		}
		ranked := make([]nameCount, 0, len(rawCounts))
		for n, c := range rawCounts {
			ranked = append(ranked, nameCount{name: n, cnt: c})
		}
		sort.Slice(ranked, func(i, j int) bool {
			if ranked[i].cnt != ranked[j].cnt {
				return ranked[i].cnt > ranked[j].cnt
			}
			return ranked[i].name < ranked[j].name
		})
		allowedNames = make(map[string]bool, min(pf.filter.Limit, len(ranked)))
		for i := 0; i < len(ranked) && i < pf.filter.Limit; i++ {
			allowedNames[ranked[i].name] = true
		}
	}

	type bucketKey struct {
		x string
		t string
	}
	counts := make(map[bucketKey]int64)
	for _, ev := range m.events {
		if ev.EventType != 2 {
			continue
		}
		if _, ok := m.eventMatchesLocked(pf, ev); !ok {
			continue
		}
		if allowedNames != nil && !allowedNames[ev.EventName] {
			continue
		}
		t, err := formatMemSeriesBucket(ev.CreatedAt, pf.loc, unit)
		if err != nil {
			return nil, err
		}
		counts[bucketKey{x: ev.EventName, t: t}]++
	}

	out := make([]domain.EventSeriesPoint, 0, len(counts))
	for k, y := range counts {
		out = append(out, domain.EventSeriesPoint{X: k.x, T: k.t, Y: y})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].T != out[j].T {
			return out[i].T < out[j].T
		}
		return out[i].X < out[j].X
	})
	return out, nil
}

func (m *MemStore) GetWebsiteEventStats(ctx context.Context, f store.AnalyticsFilter) (domain.EventStatsSummary, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	f.ExcludeBounce = false
	pf, err := m.prepareAnalyticsLocked(ctx, f)
	if err != nil {
		return domain.EventStatsSummary{}, err
	}

	var count int64
	visitors := make(map[uuid.UUID]struct{})
	visits := make(map[uuid.UUID]struct{})
	uniqueNames := make(map[string]struct{})
	for _, ev := range m.events {
		if ev.EventType != 2 {
			continue
		}
		if _, ok := m.eventMatchesLocked(pf, ev); !ok {
			continue
		}
		count++
		visitors[ev.SessionID] = struct{}{}
		visits[ev.VisitID] = struct{}{}
		uniqueNames[ev.EventName] = struct{}{}
	}
	return domain.EventStatsSummary{
		Events:       count,
		Visitors:     int64(len(visitors)),
		Visits:       int64(len(visits)),
		UniqueEvents: int64(len(uniqueNames)),
	}, nil
}

func (m *MemStore) ListEventData(ctx context.Context, f store.AnalyticsFilter, page, pageSize int) ([]domain.EventDataGroup, int, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	f.ExcludeBounce = false
	pf, err := m.prepareAnalyticsLocked(ctx, f)
	if err != nil {
		return nil, 0, err
	}
	limit, offset := normalizeMemPagePagination(page, pageSize)

	var matched []store.EventEnvelope
	for _, ev := range m.events {
		if len(m.eventData[ev.EventID]) == 0 {
			continue
		}
		if _, ok := m.eventMatchesLocked(pf, ev); ok {
			matched = append(matched, ev)
		}
	}
	total := len(matched)
	if total == 0 {
		return []domain.EventDataGroup{}, 0, nil
	}

	sort.Slice(matched, func(i, j int) bool {
		if !matched[i].CreatedAt.Equal(matched[j].CreatedAt) {
			return matched[i].CreatedAt.After(matched[j].CreatedAt)
		}
		return matched[i].EventID.String() > matched[j].EventID.String()
	})

	if offset >= total {
		return []domain.EventDataGroup{}, total, nil
	}
	end := min(offset+limit, total)
	out := make([]domain.EventDataGroup, 0, end-offset)
	for _, ev := range matched[offset:end] {
		props := sortedEventPropsCopy(m.eventData[ev.EventID])
		items := make([]domain.EventDataItem, 0, len(props))
		for _, prop := range props {
			items = append(items, domain.EventDataItem{
				WebsiteID:   ev.WebsiteID,
				EventID:     ev.EventID,
				EventName:   ev.EventName,
				DataKey:     prop.Key,
				StringValue: prop.StringValue,
				NumberValue: prop.NumberValue,
				DateValue:   prop.DateValue,
				DataType:    prop.DataType,
				CreatedAt:   ev.CreatedAt,
			})
		}
		out = append(out, domain.EventDataGroup{
			WebsiteID:       ev.WebsiteID,
			EventID:         ev.EventID,
			EventName:       ev.EventName,
			EventProperties: items,
		})
	}
	return out, total, nil
}

func (m *MemStore) GetEventDataEvents(ctx context.Context, f store.AnalyticsFilter, eventName string) ([]domain.EventDataEventRow, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	f.ExcludeBounce = false
	pf, err := m.prepareAnalyticsLocked(ctx, f)
	if err != nil {
		return nil, err
	}

	type groupKey struct {
		eventName string
		propName  string
		dataType  int16
		hasVal    bool
		strVal    string
	}
	counts := make(map[groupKey]int64)
	for _, ev := range m.events {
		if eventName != "" && ev.EventName != eventName {
			continue
		}
		if _, ok := m.eventMatchesLocked(pf, ev); !ok {
			continue
		}
		for _, prop := range m.eventData[ev.EventID] {
			gk := groupKey{
				eventName: ev.EventName,
				propName:  prop.Key,
				dataType:  prop.DataType,
			}
			if eventName != "" && prop.StringValue != nil {
				gk.hasVal = true
				gk.strVal = *prop.StringValue
			}
			counts[gk]++
		}
	}

	out := make([]domain.EventDataEventRow, 0, len(counts))
	for gk, total := range counts {
		var pv *string
		if eventName != "" && gk.hasVal {
			v := gk.strVal
			pv = &v
		}
		out = append(out, domain.EventDataEventRow{
			EventName:     gk.eventName,
			PropertyName:  gk.propName,
			DataType:      gk.dataType,
			PropertyValue: pv,
			Total:         total,
		})
	}
	if eventName != "" {
		sort.Slice(out, func(i, j int) bool {
			if out[i].EventName != out[j].EventName {
				return out[i].EventName < out[j].EventName
			}
			if out[i].PropertyName != out[j].PropertyName {
				return out[i].PropertyName < out[j].PropertyName
			}
			if out[i].DataType != out[j].DataType {
				return out[i].DataType < out[j].DataType
			}
			return out[i].Total > out[j].Total
		})
		return out, nil
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].EventName != out[j].EventName {
			return out[i].EventName < out[j].EventName
		}
		if out[i].PropertyName != out[j].PropertyName {
			return out[i].PropertyName < out[j].PropertyName
		}
		return out[i].DataType < out[j].DataType
	})
	if len(out) > 500 {
		out = out[:500]
	}
	return out, nil
}

func (m *MemStore) GetEventDataFields(ctx context.Context, f store.AnalyticsFilter, eventName string) ([]domain.EventDataFieldRow, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	f.ExcludeBounce = false
	pf, err := m.prepareAnalyticsLocked(ctx, f)
	if err != nil {
		return nil, err
	}

	type fieldKey struct {
		name     string
		dataType int16
	}
	counts := make(map[fieldKey]int64)
	for _, ev := range m.events {
		if eventName != "" && ev.EventName != eventName {
			continue
		}
		if _, ok := m.eventMatchesLocked(pf, ev); !ok {
			continue
		}
		for _, prop := range m.eventData[ev.EventID] {
			counts[fieldKey{name: prop.Key, dataType: prop.DataType}]++
		}
	}

	out := make([]domain.EventDataFieldRow, 0, len(counts))
	for k, total := range counts {
		out = append(out, domain.EventDataFieldRow{
			PropertyName: k.name,
			DataType:     k.dataType,
			Total:        total,
		})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Total != out[j].Total {
			return out[i].Total > out[j].Total
		}
		return out[i].PropertyName < out[j].PropertyName
	})
	return out, nil
}

func (m *MemStore) GetEventDataProperties(ctx context.Context, f store.AnalyticsFilter) ([]domain.EventDataEventRow, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	f.ExcludeBounce = false
	pf, err := m.prepareAnalyticsLocked(ctx, f)
	if err != nil {
		return nil, err
	}

	type propKey struct {
		eventName string
		propName  string
		dataType  int16
	}
	counts := make(map[propKey]int64)
	for _, ev := range m.events {
		if _, ok := m.eventMatchesLocked(pf, ev); !ok {
			continue
		}
		for _, prop := range m.eventData[ev.EventID] {
			counts[propKey{eventName: ev.EventName, propName: prop.Key, dataType: prop.DataType}]++
		}
	}

	out := make([]domain.EventDataEventRow, 0, len(counts))
	for k, total := range counts {
		out = append(out, domain.EventDataEventRow{
			EventName:    k.eventName,
			PropertyName: k.propName,
			DataType:     k.dataType,
			Total:        total,
		})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Total != out[j].Total {
			return out[i].Total > out[j].Total
		}
		if out[i].EventName != out[j].EventName {
			return out[i].EventName < out[j].EventName
		}
		return out[i].PropertyName < out[j].PropertyName
	})
	if len(out) > 500 {
		out = out[:500]
	}
	return out, nil
}

func (m *MemStore) GetEventDataStats(ctx context.Context, f store.AnalyticsFilter) (domain.EventDataStats, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	f.ExcludeBounce = false
	pf, err := m.prepareAnalyticsLocked(ctx, f)
	if err != nil {
		return domain.EventDataStats{}, err
	}

	eventsWithData := make(map[uuid.UUID]struct{})
	propKeys := make(map[string]struct{})
	var records int64
	for _, ev := range m.events {
		props := m.eventData[ev.EventID]
		if len(props) == 0 {
			continue
		}
		if _, ok := m.eventMatchesLocked(pf, ev); !ok {
			continue
		}
		eventsWithData[ev.EventID] = struct{}{}
		for _, prop := range props {
			propKeys[prop.Key] = struct{}{}
			records++
		}
	}
	return domain.EventDataStats{
		Events:     int64(len(eventsWithData)),
		Properties: int64(len(propKeys)),
		Records:    records,
	}, nil
}

func (m *MemStore) GetEventDataValues(
	ctx context.Context,
	f store.AnalyticsFilter,
	eventName, propertyName string,
	dataType int16,
) ([]domain.EventDataValueRow, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	f.ExcludeBounce = false
	pf, err := m.prepareAnalyticsLocked(ctx, f)
	if err != nil {
		return nil, err
	}

	counts := make(map[string]int64)
	var grandTotal int64
	for _, ev := range m.events {
		if ev.EventType != 2 {
			continue
		}
		if eventName != "" && ev.EventName != eventName {
			continue
		}
		if _, ok := m.eventMatchesLocked(pf, ev); !ok {
			continue
		}
		for _, prop := range m.eventData[ev.EventID] {
			if prop.Key != propertyName {
				continue
			}
			if dataType == store.DataTypeArray {
				if prop.DataType != store.DataTypeArray {
					continue
				}
				for _, elem := range parseMemJSONArray(prop.StringValue) {
					counts[elem]++
					grandTotal++
				}
				continue
			}
			if dataType > 0 && prop.DataType != dataType {
				continue
			}
			counts[formatMemDataValue(prop)]++
			grandTotal++
		}
	}

	out := make([]domain.EventDataValueRow, 0, len(counts))
	for v, total := range counts {
		out = append(out, domain.EventDataValueRow{
			Value:      v,
			Total:      total,
			GrandTotal: grandTotal,
		})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Total != out[j].Total {
			return out[i].Total > out[j].Total
		}
		return out[i].Value < out[j].Value
	})
	if len(out) > 100 {
		out = out[:100]
	}
	return out, nil
}

func (m *MemStore) GetEventDataByID(_ context.Context, websiteID, eventID uuid.UUID) ([]domain.EventDataItem, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	var matchedEv *store.EventEnvelope
	for i := range m.events {
		if m.events[i].WebsiteID == websiteID && m.events[i].EventID == eventID {
			matchedEv = &m.events[i]
			break
		}
	}
	if matchedEv == nil || len(m.eventData[eventID]) == 0 {
		return []domain.EventDataItem{}, nil
	}
	props := sortedEventPropsCopy(m.eventData[eventID])
	out := make([]domain.EventDataItem, 0, len(props))
	for _, prop := range props {
		out = append(out, domain.EventDataItem{
			WebsiteID:   matchedEv.WebsiteID,
			EventID:     matchedEv.EventID,
			EventName:   matchedEv.EventName,
			DataKey:     prop.Key,
			StringValue: prop.StringValue,
			NumberValue: prop.NumberValue,
			DateValue:   prop.DateValue,
			DataType:    prop.DataType,
			CreatedAt:   matchedEv.CreatedAt,
		})
	}
	return out, nil
}

func (m *MemStore) GetEventDataPivot(
	ctx context.Context,
	f store.AnalyticsFilter,
	pq store.PivotQuery,
	page, pageSize int,
) ([]domain.DataPivotRow, int, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	pf, err := m.prepareMemPivotLocked(ctx, f, pq, "event")
	if err != nil {
		return nil, 0, err
	}
	limit, offset := normalizeMemPagePagination(page, pageSize)

	var matched []store.EventEnvelope
	for _, ev := range m.events {
		if len(m.eventData[ev.EventID]) == 0 {
			continue
		}
		if pq.EventName != "" && ev.EventName != pq.EventName {
			continue
		}
		if _, ok := m.eventMatchesLocked(pf, ev); ok {
			matched = append(matched, ev)
		}
	}
	total := len(matched)
	if total == 0 {
		return []domain.DataPivotRow{}, 0, nil
	}

	sort.Slice(matched, func(i, j int) bool {
		if !matched[i].CreatedAt.Equal(matched[j].CreatedAt) {
			return matched[i].CreatedAt.After(matched[j].CreatedAt)
		}
		return matched[i].EventID.String() > matched[j].EventID.String()
	})
	if offset >= total {
		return []domain.DataPivotRow{}, total, nil
	}
	end := min(offset+limit, total)
	out := make([]domain.DataPivotRow, 0, end-offset)
	for _, ev := range matched[offset:end] {
		props := sortedEventPropsCopy(m.eventData[ev.EventID])
		keys := make([]string, len(props))
		vals := make([]string, len(props))
		for i, prop := range props {
			keys[i] = prop.Key
			vals[i] = formatMemPivotValue(prop, pf.loc)
		}
		out = append(out, domain.DataPivotRow{
			EventID:        ev.EventID,
			SessionID:      ev.SessionID,
			EventName:      ev.EventName,
			URLPath:        ev.URLPath,
			CreatedAt:      ev.CreatedAt,
			PropertyKeys:   keys,
			PropertyValues: vals,
		})
	}
	return out, total, nil
}

func (m *MemStore) GetEventDataArraySeries(ctx context.Context, f store.AnalyticsFilter, pq store.PivotQuery) ([]domain.PivotSeriesPoint, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	pf, err := m.prepareMemPivotLocked(ctx, f, pq, "event")
	if err != nil {
		return nil, err
	}
	unit, err := resolveMemSeriesUnit(pf)
	if err != nil {
		return nil, err
	}

	type bucketKey struct {
		x string
		t string
	}
	counts := make(map[bucketKey]float64)
	for _, ev := range m.events {
		if ev.EventType != 2 || (pq.EventName != "" && ev.EventName != pq.EventName) {
			continue
		}
		if _, ok := m.eventMatchesLocked(pf, ev); !ok {
			continue
		}
		for _, prop := range m.eventData[ev.EventID] {
			if prop.Key != pq.PropertyName || prop.DataType != store.DataTypeArray {
				continue
			}
			t, err := formatMemSeriesBucket(ev.CreatedAt, pf.loc, unit)
			if err != nil {
				return nil, err
			}
			for _, elem := range parseMemJSONArray(prop.StringValue) {
				counts[bucketKey{x: elem, t: t}]++
			}
		}
	}

	out := make([]domain.PivotSeriesPoint, 0, len(counts))
	for k, y := range counts {
		out = append(out, domain.PivotSeriesPoint{X: k.x, T: k.t, Y: y})
	}
	return sortMemPivotSeries(out), nil
}

func (m *MemStore) GetEventDataDateSeries(ctx context.Context, f store.AnalyticsFilter, pq store.PivotQuery) ([]domain.PivotSeriesPoint, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	pf, err := m.prepareMemPivotLocked(ctx, f, pq, "event")
	if err != nil {
		return nil, err
	}

	counts := make(map[string]float64)
	for _, ev := range m.events {
		if ev.EventType != 2 || (pq.EventName != "" && ev.EventName != pq.EventName) {
			continue
		}
		if _, ok := m.eventMatchesLocked(pf, ev); !ok {
			continue
		}
		for _, prop := range m.eventData[ev.EventID] {
			if prop.Key != pq.PropertyName || prop.DataType != store.DataTypeDate || prop.DateValue == nil {
				continue
			}
			t := prop.DateValue.In(pf.loc).Format("2006-01-02T15:04:05Z")
			counts[t]++
		}
	}

	out := make([]domain.PivotSeriesPoint, 0, len(counts))
	for t, y := range counts {
		out = append(out, domain.PivotSeriesPoint{T: t, Y: y})
	}
	return sortMemPivotSeries(out), nil
}

func (m *MemStore) GetEventDataNumericSeries(ctx context.Context, f store.AnalyticsFilter, pq store.PivotQuery) ([]domain.PivotSeriesPoint, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	pf, err := m.prepareMemPivotLocked(ctx, f, pq, "event")
	if err != nil {
		return nil, err
	}
	metric, err := validateMemNumericMetric(pq.Metric)
	if err != nil {
		return nil, err
	}
	unit, err := resolveMemSeriesUnit(pf)
	if err != nil {
		return nil, err
	}

	type bucketAgg struct {
		sum      float64
		numCount int64
		rowCount int64
	}
	buckets := make(map[string]*bucketAgg)
	for _, ev := range m.events {
		if ev.EventType != 2 || (pq.EventName != "" && ev.EventName != pq.EventName) {
			continue
		}
		if _, ok := m.eventMatchesLocked(pf, ev); !ok {
			continue
		}
		for _, prop := range m.eventData[ev.EventID] {
			if prop.Key != pq.PropertyName || prop.DataType != store.DataTypeNumber {
				continue
			}
			t, err := formatMemSeriesBucket(ev.CreatedAt, pf.loc, unit)
			if err != nil {
				return nil, err
			}
			agg := buckets[t]
			if agg == nil {
				agg = &bucketAgg{}
				buckets[t] = agg
			}
			agg.rowCount++
			if prop.NumberValue != nil {
				agg.sum += *prop.NumberValue
				agg.numCount++
			}
		}
	}

	out := make([]domain.PivotSeriesPoint, 0, len(buckets))
	for t, agg := range buckets {
		var y float64
		switch metric {
		case "sum":
			y = agg.sum
		case "avg":
			if agg.numCount > 0 {
				y = agg.sum / float64(agg.numCount)
			}
		case "count":
			y = float64(agg.rowCount)
		}
		out = append(out, domain.PivotSeriesPoint{T: t, Y: y})
	}
	return sortMemPivotSeries(out), nil
}

func (m *MemStore) GetEventDataNumericStats(ctx context.Context, f store.AnalyticsFilter, pq store.PivotQuery) (domain.NumericStats, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	pf, err := m.prepareMemPivotLocked(ctx, f, pq, "event")
	if err != nil {
		return domain.NumericStats{}, err
	}

	var vals []float64
	for _, ev := range m.events {
		if ev.EventType != 2 || (pq.EventName != "" && ev.EventName != pq.EventName) {
			continue
		}
		if _, ok := m.eventMatchesLocked(pf, ev); !ok {
			continue
		}
		for _, prop := range m.eventData[ev.EventID] {
			if prop.Key == pq.PropertyName && prop.DataType == store.DataTypeNumber && prop.NumberValue != nil {
				vals = append(vals, *prop.NumberValue)
			}
		}
	}
	return computeMemNumericStats(vals), nil
}

func (m *MemStore) GetEventDataPropertySeries(ctx context.Context, f store.AnalyticsFilter, pq store.PivotQuery) ([]domain.PivotSeriesPoint, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	pf, err := m.prepareMemPivotLocked(ctx, f, pq, "event")
	if err != nil {
		return nil, err
	}
	unit, err := resolveMemSeriesUnit(pf)
	if err != nil {
		return nil, err
	}

	type bucketKey struct {
		x string
		t string
	}
	counts := make(map[bucketKey]float64)
	for _, ev := range m.events {
		if ev.EventType != 2 || (pq.EventName != "" && ev.EventName != pq.EventName) {
			continue
		}
		if _, ok := m.eventMatchesLocked(pf, ev); !ok {
			continue
		}
		for _, prop := range m.eventData[ev.EventID] {
			if prop.Key != pq.PropertyName || (prop.DataType != store.DataTypeString && prop.DataType != store.DataTypeBoolean) {
				continue
			}
			x := ""
			if prop.StringValue != nil {
				x = *prop.StringValue
			}
			t, err := formatMemSeriesBucket(ev.CreatedAt, pf.loc, unit)
			if err != nil {
				return nil, err
			}
			counts[bucketKey{x: x, t: t}]++
		}
	}

	out := make([]domain.PivotSeriesPoint, 0, len(counts))
	for k, y := range counts {
		out = append(out, domain.PivotSeriesPoint{X: k.x, T: k.t, Y: y})
	}
	return sortMemPivotSeries(out), nil
}

func (m *MemStore) ListWebsiteSessions(
	ctx context.Context,
	f store.AnalyticsFilter,
	page, pageSize, maxResults int,
) ([]domain.WebsiteSessionRow, int, bool, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	f.ExcludeBounce = false
	pf, err := m.prepareAnalyticsLocked(ctx, f)
	if err != nil {
		return nil, 0, false, err
	}
	limit, offset := normalizeMemPagePagination(page, pageSize)
	search := strings.ToLower(strings.TrimSpace(pf.filter.Search))

	type groupKey struct {
		sessionID uuid.UUID
		hostname  string
	}
	type sessAgg struct {
		sess    MemSession
		firstAt time.Time
		lastAt  time.Time
		visits  map[uuid.UUID]struct{}
		views   int64
		events  int64
	}
	groups := make(map[groupKey]*sessAgg)
	for _, ev := range m.events {
		sess, ok := m.eventMatchesLocked(pf, ev)
		if !ok || sess.SessionID == uuid.Nil {
			continue
		}
		if search != "" {
			if !strings.Contains(strings.ToLower(sess.DistinctID), search) &&
				!strings.Contains(strings.ToLower(sess.City), search) &&
				!strings.Contains(strings.ToLower(sess.Browser), search) &&
				!strings.Contains(strings.ToLower(sess.OS), search) &&
				!strings.Contains(strings.ToLower(sess.Device), search) {
				continue
			}
		}
		gk := groupKey{sessionID: ev.SessionID, hostname: ev.Hostname}
		agg, exists := groups[gk]
		if !exists {
			agg = &sessAgg{
				sess:    sess,
				firstAt: ev.CreatedAt,
				lastAt:  ev.CreatedAt,
				visits:  make(map[uuid.UUID]struct{}),
			}
			groups[gk] = agg
		} else {
			if ev.CreatedAt.Before(agg.firstAt) {
				agg.firstAt = ev.CreatedAt
			}
			if ev.CreatedAt.After(agg.lastAt) {
				agg.lastAt = ev.CreatedAt
			}
		}
		agg.visits[ev.VisitID] = struct{}{}
		if ev.EventType == 1 {
			agg.views++
		} else if ev.EventType == 2 {
			agg.events++
		}
	}

	rows := make([]domain.WebsiteSessionRow, 0, len(groups))
	for gk, agg := range groups {
		rows = append(rows, domain.WebsiteSessionRow{
			ID:        gk.sessionID,
			WebsiteID: agg.sess.WebsiteID,
			Hostname:  gk.hostname,
			Browser:   agg.sess.Browser,
			OS:        agg.sess.OS,
			Device:    agg.sess.Device,
			Screen:    agg.sess.Screen,
			Language:  agg.sess.Language,
			Country:   strings.TrimSpace(agg.sess.Country),
			Region:    agg.sess.Region,
			City:      agg.sess.City,
			FirstAt:   agg.firstAt,
			LastAt:    agg.lastAt,
			CreatedAt: agg.lastAt,
			Visits:    int64(len(agg.visits)),
			Views:     agg.views,
			Events:    agg.events,
		})
	}

	total := len(rows)
	isCapped := maxResults > 0 && total > maxResults
	if maxResults > 0 && total > maxResults {
		total = maxResults
	}
	if total == 0 {
		return []domain.WebsiteSessionRow{}, 0, isCapped, nil
	}

	sort.Slice(rows, func(i, j int) bool {
		if !rows[i].LastAt.Equal(rows[j].LastAt) {
			return rows[i].LastAt.After(rows[j].LastAt)
		}
		return rows[i].ID.String() < rows[j].ID.String()
	})
	if offset >= total {
		return []domain.WebsiteSessionRow{}, total, isCapped, nil
	}
	end := min(offset+limit, total)
	return rows[offset:end], total, isCapped, nil
}

func (m *MemStore) GetWebsiteSessionStats(ctx context.Context, f store.AnalyticsFilter) (domain.SessionStats, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	f.ExcludeBounce = false
	pf, err := m.prepareAnalyticsLocked(ctx, f)
	if err != nil {
		return domain.SessionStats{}, err
	}

	var pageviews, events int64
	visitors := make(map[uuid.UUID]struct{})
	visits := make(map[uuid.UUID]struct{})
	countries := make(map[string]struct{})
	for _, ev := range m.events {
		sess, ok := m.eventMatchesLocked(pf, ev)
		if !ok {
			continue
		}
		if ev.EventType == 1 {
			pageviews++
		} else if ev.EventType == 2 {
			events++
		}
		visitors[ev.SessionID] = struct{}{}
		visits[ev.VisitID] = struct{}{}
		if c := strings.TrimSpace(sess.Country); c != "" {
			countries[c] = struct{}{}
		}
	}
	return domain.SessionStats{
		Pageviews: pageviews,
		Visitors:  int64(len(visitors)),
		Visits:    int64(len(visits)),
		Countries: int64(len(countries)),
		Events:    events,
	}, nil
}

func (m *MemStore) GetWeeklyTraffic(ctx context.Context, f store.AnalyticsFilter) ([7][24]int64, error) {
	var matrix [7][24]int64

	m.mu.RLock()
	defer m.mu.RUnlock()

	pf, err := m.prepareAnalyticsLocked(ctx, f)
	if err != nil {
		return matrix, err
	}

	var buckets [7][24]map[uuid.UUID]struct{}
	for _, ev := range m.events {
		if ev.EventType == 2 {
			continue
		}
		if _, ok := m.eventMatchesLocked(pf, ev); !ok {
			continue
		}
		local := ev.CreatedAt.In(pf.loc)
		dow := int(local.Weekday())
		hr := local.Hour()
		if buckets[dow][hr] == nil {
			buckets[dow][hr] = make(map[uuid.UUID]struct{})
		}
		buckets[dow][hr][ev.SessionID] = struct{}{}
	}
	for d := 0; d < 7; d++ {
		for h := 0; h < 24; h++ {
			matrix[d][h] = int64(len(buckets[d][h]))
		}
	}
	return matrix, nil
}

func (m *MemStore) getLinkedDistinctIDsLocked(websiteID, sessionID uuid.UUID) []string {
	siteLinks := m.sessionLinks[websiteID]
	if siteLinks == nil {
		return []string{}
	}
	links := siteLinks[sessionID]
	out := make([]string, 0, len(links))
	for id := range links {
		out = append(out, id)
	}
	sort.Strings(out)
	return out
}

func (m *MemStore) getLinkedSessionIDsLocked(websiteID uuid.UUID, distinctID string) []domain.LinkedSession {
	siteLinks := m.sessionLinks[websiteID]
	if siteLinks == nil {
		return []domain.LinkedSession{}
	}
	out := []domain.LinkedSession{}
	for sid, links := range siteLinks {
		if createdAt, ok := links[distinctID]; ok {
			out = append(out, domain.LinkedSession{
				SessionID: sid,
				CreatedAt: createdAt,
			})
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if !out[i].CreatedAt.Equal(out[j].CreatedAt) {
			return out[i].CreatedAt.Before(out[j].CreatedAt)
		}
		return out[i].SessionID.String() < out[j].SessionID.String()
	})
	return out
}

func (m *MemStore) GetWebsiteSession(_ context.Context, websiteID, sessionID uuid.UUID) (domain.WebsiteSessionDetail, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	sess, ok := m.analyticsSessions[sessionID]
	if !ok || sess.WebsiteID != websiteID {
		return domain.WebsiteSessionDetail{}, domain.ErrNotFound
	}

	type visitRange struct {
		minTime time.Time
		maxTime time.Time
		views   int64
		events  int64
	}
	byVisit := make(map[uuid.UUID]*visitRange)
	var (
		hasEvents      bool
		firstAt        time.Time
		lastAt         time.Time
		latestHost     string
		latestHostTime time.Time
		latestHostID   string
		firstRef       string
		firstRefTime   time.Time
		firstRefID     string
	)

	for _, ev := range m.events {
		if ev.WebsiteID != websiteID || ev.SessionID != sessionID || ev.EventType == 5 {
			continue
		}
		if !hasEvents {
			hasEvents = true
			firstAt, lastAt = ev.CreatedAt, ev.CreatedAt
		} else {
			if ev.CreatedAt.Before(firstAt) {
				firstAt = ev.CreatedAt
			}
			if ev.CreatedAt.After(lastAt) {
				lastAt = ev.CreatedAt
			}
		}
		if ev.Hostname != "" {
			if latestHost == "" || ev.CreatedAt.After(latestHostTime) ||
				(ev.CreatedAt.Equal(latestHostTime) && ev.EventID.String() > latestHostID) {
				latestHost = ev.Hostname
				latestHostTime = ev.CreatedAt
				latestHostID = ev.EventID.String()
			}
		}
		if ev.ReferrerDomain != "" && ev.ReferrerDomain != memStripWWW(ev.Hostname) {
			if firstRef == "" || ev.CreatedAt.Before(firstRefTime) ||
				(ev.CreatedAt.Equal(firstRefTime) && ev.EventID.String() < firstRefID) {
				firstRef = ev.ReferrerDomain
				firstRefTime = ev.CreatedAt
				firstRefID = ev.EventID.String()
			}
		}

		vr, exists := byVisit[ev.VisitID]
		if !exists {
			vr = &visitRange{minTime: ev.CreatedAt, maxTime: ev.CreatedAt}
			byVisit[ev.VisitID] = vr
		} else {
			if ev.CreatedAt.Before(vr.minTime) {
				vr.minTime = ev.CreatedAt
			}
			if ev.CreatedAt.After(vr.maxTime) {
				vr.maxTime = ev.CreatedAt
			}
		}
		if ev.EventType == 1 {
			vr.views++
		} else if ev.EventType == 2 {
			vr.events++
		}
	}

	if !hasEvents {
		return domain.WebsiteSessionDetail{}, domain.ErrNotFound
	}

	var views, events, totalTime int64
	for _, vr := range byVisit {
		views += vr.views
		events += vr.events
		totalTime += int64(math.Floor(vr.maxTime.Sub(vr.minTime).Seconds()))
	}

	detail := domain.WebsiteSessionDetail{
		ID:             sess.SessionID,
		WebsiteID:      sess.WebsiteID,
		DistinctID:     sess.DistinctID,
		Hostname:       latestHost,
		Browser:        sess.Browser,
		OS:             sess.OS,
		Device:         sess.Device,
		Screen:         sess.Screen,
		Language:       sess.Language,
		Country:        strings.TrimSpace(sess.Country),
		Region:         sess.Region,
		City:           sess.City,
		ReferrerDomain: firstRef,
		FirstAt:        firstAt,
		LastAt:         lastAt,
		Visits:         int64(len(byVisit)),
		Views:          views,
		Events:         events,
		TotalTime:      totalTime,
	}

	distinctIDs := m.getLinkedDistinctIDsLocked(websiteID, sessionID)
	if len(distinctIDs) == 0 && detail.DistinctID != "" {
		distinctIDs = []string{detail.DistinctID}
	}
	if distinctIDs == nil {
		distinctIDs = []string{}
	}
	detail.DistinctIDs = distinctIDs

	if len(distinctIDs) == 1 {
		detail.DistinctID = distinctIDs[0]
		linked := m.getLinkedSessionIDsLocked(websiteID, detail.DistinctID)
		seen := map[uuid.UUID]struct{}{sessionID: {}}
		for _, ls := range linked {
			seen[ls.SessionID] = struct{}{}
		}
		detail.StitchedSessionCount = len(seen)
	} else {
		detail.DistinctID = ""
		detail.StitchedSessionCount = 1
	}

	return detail, nil
}

func (m *MemStore) DeleteWebsiteSession(_ context.Context, websiteID, sessionID uuid.UUID) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	sess, ok := m.analyticsSessions[sessionID]
	if !ok || sess.WebsiteID != websiteID {
		return domain.ErrNotFound
	}
	delete(m.analyticsSessions, sessionID)
	delete(m.sessionData, sessionID)
	if siteLinks := m.sessionLinks[websiteID]; siteLinks != nil {
		delete(siteLinks, sessionID)
	}

	keptEvents := m.events[:0]
	for _, ev := range m.events {
		if ev.WebsiteID == websiteID && ev.SessionID == sessionID {
			delete(m.eventData, ev.EventID)
			continue
		}
		keptEvents = append(keptEvents, ev)
	}
	clear(m.events[len(keptEvents):])
	m.events = keptEvents

	keptIdentifies := m.identifies[:0]
	for _, env := range m.identifies {
		if env.WebsiteID == websiteID && env.SessionID == sessionID {
			continue
		}
		keptIdentifies = append(keptIdentifies, env)
	}
	clear(m.identifies[len(keptIdentifies):])
	m.identifies = keptIdentifies

	keptRevenues := m.revenues[:0]
	for _, rev := range m.revenues {
		if rev.WebsiteID == websiteID && rev.SessionID == sessionID {
			continue
		}
		keptRevenues = append(keptRevenues, rev)
	}
	clear(m.revenues[len(keptRevenues):])
	m.revenues = keptRevenues

	m.clearSessionPhase7Locked(websiteID, sessionID)

	return nil
}

func (m *MemStore) GetLinkedDistinctIDs(_ context.Context, websiteID, sessionID uuid.UUID) ([]string, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.getLinkedDistinctIDsLocked(websiteID, sessionID), nil
}

func (m *MemStore) GetLinkedSessionIDs(_ context.Context, websiteID uuid.UUID, distinctID string) ([]domain.LinkedSession, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.getLinkedSessionIDsLocked(websiteID, distinctID), nil
}

func (m *MemStore) GetSessionActivity(
	_ context.Context,
	websiteID uuid.UUID,
	sessionIDs []uuid.UUID,
	startAt, endAt time.Time,
) ([]domain.SessionActivityRow, error) {
	if len(sessionIDs) == 0 {
		return []domain.SessionActivityRow{}, nil
	}
	m.mu.RLock()
	defer m.mu.RUnlock()

	idSet := make(map[uuid.UUID]bool, len(sessionIDs))
	for _, id := range sessionIDs {
		idSet[id] = true
	}

	var matched []store.EventEnvelope
	for _, ev := range m.events {
		if ev.WebsiteID != websiteID || !idSet[ev.SessionID] || ev.EventType == 5 {
			continue
		}
		if ev.CreatedAt.Before(startAt) || ev.CreatedAt.After(endAt) {
			continue
		}
		matched = append(matched, ev)
	}

	sort.Slice(matched, func(i, j int) bool {
		if !matched[i].CreatedAt.Equal(matched[j].CreatedAt) {
			return matched[i].CreatedAt.After(matched[j].CreatedAt)
		}
		return matched[i].EventID.String() > matched[j].EventID.String()
	})
	if len(matched) > 500 {
		matched = matched[:500]
	}

	out := make([]domain.SessionActivityRow, 0, len(matched))
	for _, ev := range matched {
		out = append(out, domain.SessionActivityRow{
			CreatedAt:      ev.CreatedAt,
			URLPath:        ev.URLPath,
			URLQuery:       ev.URLQuery,
			ReferrerDomain: ev.ReferrerDomain,
			EventName:      ev.EventName,
			Hostname:       ev.Hostname,
			EventID:        ev.EventID,
			VisitID:        ev.VisitID,
			EventType:      ev.EventType,
			HasData:        len(m.eventData[ev.EventID]) > 0,
		})
	}
	return out, nil
}

func (m *MemStore) GetSessionProperties(_ context.Context, websiteID, sessionID uuid.UUID) ([]domain.SessionDataPropertyRow, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	props := m.sessionData[sessionID]
	if len(props) == 0 {
		return []domain.SessionDataPropertyRow{}, nil
	}
	out := make([]domain.SessionDataPropertyRow, 0, len(props))
	for _, p := range props {
		if p.WebsiteID != websiteID {
			continue
		}
		cloned := cloneDataProperty(p.DataProperty)
		if cloned.DataType == store.DataTypeNumber && cloned.StringValue != nil {
			s := strings.ReplaceAll(*cloned.StringValue, ".0000", "")
			cloned.StringValue = &s
		}
		out = append(out, domain.SessionDataPropertyRow{
			WebsiteID:   p.WebsiteID,
			SessionID:   sessionID,
			DataKey:     cloned.Key,
			DataType:    cloned.DataType,
			StringValue: cloned.StringValue,
			NumberValue: cloned.NumberValue,
			DateValue:   cloned.DateValue,
			CreatedAt:   p.CreatedAt,
		})
	}
	sort.Slice(out, func(i, j int) bool {
		return out[i].DataKey < out[j].DataKey
	})
	return out, nil
}

func (m *MemStore) GetSessionDataProperties(ctx context.Context, f store.AnalyticsFilter, propertyName string) ([]domain.EventDataFieldRow, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	f.ExcludeBounce = false
	pf, err := m.prepareAnalyticsLocked(ctx, f)
	if err != nil {
		return nil, err
	}

	filteredSessions := m.filteredSessionIDsLocked(pf)
	type fieldKey struct {
		name     string
		dataType int16
	}
	counts := make(map[fieldKey]map[uuid.UUID]struct{})
	for sid := range filteredSessions {
		props := m.sessionData[sid]
		if len(props) == 0 {
			continue
		}
		if propertyName != "" {
			if p, ok := props[propertyName]; !ok || p.WebsiteID != pf.filter.WebsiteID {
				continue
			}
		}
		for _, p := range props {
			if p.WebsiteID != pf.filter.WebsiteID {
				continue
			}
			fk := fieldKey{name: p.Key, dataType: p.DataType}
			if counts[fk] == nil {
				counts[fk] = make(map[uuid.UUID]struct{})
			}
			counts[fk][sid] = struct{}{}
		}
	}

	out := make([]domain.EventDataFieldRow, 0, len(counts))
	for fk, sids := range counts {
		out = append(out, domain.EventDataFieldRow{
			PropertyName: fk.name,
			DataType:     fk.dataType,
			Total:        int64(len(sids)),
		})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Total != out[j].Total {
			return out[i].Total > out[j].Total
		}
		return out[i].PropertyName < out[j].PropertyName
	})
	if len(out) > 500 {
		out = out[:500]
	}
	return out, nil
}

func (m *MemStore) GetSessionDataValues(
	ctx context.Context,
	f store.AnalyticsFilter,
	propertyName string,
	dataType int16,
) ([]domain.SessionDataValueRow, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	f.ExcludeBounce = false
	pf, err := m.prepareAnalyticsLocked(ctx, f)
	if err != nil {
		return nil, err
	}

	counts := make(map[string]int64)
	for _, ev := range m.events {
		if _, ok := m.eventMatchesLocked(pf, ev); !ok {
			continue
		}
		p, ok := m.sessionData[ev.SessionID][propertyName]
		if !ok || p.WebsiteID != pf.filter.WebsiteID {
			continue
		}
		if dataType == store.DataTypeArray {
			if p.DataType != store.DataTypeArray {
				continue
			}
			for _, elem := range parseMemJSONArray(p.StringValue) {
				counts[elem]++
			}
			continue
		}
		if dataType > 0 && p.DataType != dataType {
			continue
		}
		counts[formatMemDataValue(p.DataProperty)]++
	}

	out := make([]domain.SessionDataValueRow, 0, len(counts))
	for v, total := range counts {
		out = append(out, domain.SessionDataValueRow{Value: v, Total: total})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Total != out[j].Total {
			return out[i].Total > out[j].Total
		}
		return out[i].Value < out[j].Value
	})
	if len(out) > 500 {
		out = out[:500]
	}
	return out, nil
}

func (m *MemStore) GetSessionDataPivot(
	ctx context.Context,
	f store.AnalyticsFilter,
	pq store.PivotQuery,
	page, pageSize int,
) ([]domain.DataPivotRow, int, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	pf, err := m.prepareMemPivotLocked(ctx, f, pq, "session")
	if err != nil {
		return nil, 0, err
	}
	limit, offset := normalizeMemPagePagination(page, pageSize)

	filteredSessions := m.filteredSessionIDsLocked(pf)
	type pivotEntry struct {
		row           domain.DataPivotRow
		sortCreatedAt time.Time
	}
	var entries []pivotEntry
	for sid := range filteredSessions {
		rawProps := m.sessionData[sid]
		if len(rawProps) == 0 {
			continue
		}
		var props []memSessionProp
		for _, p := range rawProps {
			if p.WebsiteID == pf.filter.WebsiteID {
				props = append(props, p)
			}
		}
		if len(props) == 0 {
			continue
		}

		var sortCreatedAt time.Time
		if pq.PropertyName != "" {
			target, ok := rawProps[pq.PropertyName]
			if !ok || target.WebsiteID != pf.filter.WebsiteID {
				continue
			}
			sortCreatedAt = target.CreatedAt
		}

		sort.Slice(props, func(i, j int) bool {
			return props[i].Key < props[j].Key
		})
		keys := make([]string, len(props))
		vals := make([]string, len(props))
		var distinctID string
		var maxCreatedAt time.Time
		for i, p := range props {
			keys[i] = p.Key
			vals[i] = formatMemPivotValue(p.DataProperty, pf.loc)
			if p.DistinctID > distinctID {
				distinctID = p.DistinctID
			}
			if i == 0 || p.CreatedAt.After(maxCreatedAt) {
				maxCreatedAt = p.CreatedAt
			}
		}
		if pq.PropertyName == "" {
			sortCreatedAt = maxCreatedAt
		}
		entries = append(entries, pivotEntry{
			row: domain.DataPivotRow{
				SessionID:      sid,
				DistinctID:     distinctID,
				CreatedAt:      maxCreatedAt,
				PropertyKeys:   keys,
				PropertyValues: vals,
			},
			sortCreatedAt: sortCreatedAt,
		})
	}

	total := len(entries)
	if total == 0 {
		return []domain.DataPivotRow{}, 0, nil
	}

	sort.Slice(entries, func(i, j int) bool {
		if !entries[i].sortCreatedAt.Equal(entries[j].sortCreatedAt) {
			return entries[i].sortCreatedAt.After(entries[j].sortCreatedAt)
		}
		return entries[i].row.SessionID.String() < entries[j].row.SessionID.String()
	})
	if offset >= total {
		return []domain.DataPivotRow{}, total, nil
	}
	end := min(offset+limit, total)
	out := make([]domain.DataPivotRow, 0, end-offset)
	for _, e := range entries[offset:end] {
		out = append(out, e.row)
	}
	return out, total, nil
}

func (m *MemStore) GetSessionDataActivityStats(
	ctx context.Context,
	f store.AnalyticsFilter,
	pq store.PivotQuery,
) ([]domain.SessionDataActivityStatsRow, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	pf, err := m.prepareMemPivotLocked(ctx, f, pq, "session")
	if err != nil {
		return nil, err
	}

	filteredSessions := m.filteredSessionIDsLocked(pf)
	type sessStats struct {
		visits   map[uuid.UUID]struct{}
		activity int64
		views    int64
		events   int64
	}
	bySession := make(map[uuid.UUID]*sessStats, len(filteredSessions))
	for _, ev := range m.events {
		if ev.WebsiteID != pf.filter.WebsiteID || ev.EventType == 5 ||
			ev.CreatedAt.Before(pf.filter.StartAt) || ev.CreatedAt.After(pf.filter.EndAt) {
			continue
		}
		if _, ok := filteredSessions[ev.SessionID]; !ok {
			continue
		}
		st := bySession[ev.SessionID]
		if st == nil {
			st = &sessStats{visits: make(map[uuid.UUID]struct{})}
			bySession[ev.SessionID] = st
		}
		st.visits[ev.VisitID] = struct{}{}
		st.activity++
		if ev.EventType == 1 {
			st.views++
		} else if ev.EventType == 2 {
			st.events++
		}
	}

	type labelAgg struct {
		activity int64
		sessions map[uuid.UUID]struct{}
		visits   int64
		views    int64
		events   int64
	}
	byLabel := make(map[string]*labelAgg)
	for sid, st := range bySession {
		p, ok := m.sessionData[sid][pq.PropertyName]
		if !ok || p.WebsiteID != pf.filter.WebsiteID || p.DataType != store.DataTypeString || p.StringValue == nil || *p.StringValue == "" {
			continue
		}
		la := byLabel[*p.StringValue]
		if la == nil {
			la = &labelAgg{sessions: make(map[uuid.UUID]struct{})}
			byLabel[*p.StringValue] = la
		}
		la.activity += st.activity
		la.sessions[sid] = struct{}{}
		la.visits += int64(len(st.visits))
		la.views += st.views
		la.events += st.events
	}

	out := make([]domain.SessionDataActivityStatsRow, 0, len(byLabel))
	for label, la := range byLabel {
		out = append(out, domain.SessionDataActivityStatsRow{
			Label:    label,
			Activity: la.activity,
			Sessions: int64(len(la.sessions)),
			Visits:   la.visits,
			Views:    la.views,
			Events:   la.events,
		})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Activity != out[j].Activity {
			return out[i].Activity > out[j].Activity
		}
		return out[i].Label < out[j].Label
	})
	if len(out) > 100 {
		out = out[:100]
	}
	return out, nil
}

func (m *MemStore) GetSessionDataArraySeries(ctx context.Context, f store.AnalyticsFilter, pq store.PivotQuery) ([]domain.PivotSeriesPoint, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	pf, err := m.prepareMemPivotLocked(ctx, f, pq, "session")
	if err != nil {
		return nil, err
	}
	unit, err := resolveMemSeriesUnit(pf)
	if err != nil {
		return nil, err
	}

	type bucketKey struct {
		x string
		t string
	}
	buckets := make(map[bucketKey]map[uuid.UUID]struct{})
	for sid := range m.filteredSessionIDsLocked(pf) {
		p, ok := m.sessionData[sid][pq.PropertyName]
		if !ok || p.WebsiteID != pf.filter.WebsiteID || p.DataType != store.DataTypeArray {
			continue
		}
		t, err := formatMemSeriesBucket(p.CreatedAt, pf.loc, unit)
		if err != nil {
			return nil, err
		}
		for _, elem := range parseMemJSONArray(p.StringValue) {
			bk := bucketKey{x: elem, t: t}
			if buckets[bk] == nil {
				buckets[bk] = make(map[uuid.UUID]struct{})
			}
			buckets[bk][sid] = struct{}{}
		}
	}

	out := make([]domain.PivotSeriesPoint, 0, len(buckets))
	for bk, sids := range buckets {
		out = append(out, domain.PivotSeriesPoint{X: bk.x, T: bk.t, Y: float64(len(sids))})
	}
	return sortMemPivotSeries(out), nil
}

func (m *MemStore) GetSessionDataDateSeries(ctx context.Context, f store.AnalyticsFilter, pq store.PivotQuery) ([]domain.PivotSeriesPoint, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	pf, err := m.prepareMemPivotLocked(ctx, f, pq, "session")
	if err != nil {
		return nil, err
	}

	buckets := make(map[string]map[uuid.UUID]struct{})
	for sid := range m.filteredSessionIDsLocked(pf) {
		p, ok := m.sessionData[sid][pq.PropertyName]
		if !ok || p.WebsiteID != pf.filter.WebsiteID || p.DataType != store.DataTypeDate || p.DateValue == nil {
			continue
		}
		t := p.DateValue.In(pf.loc).Format("2006-01-02T15:04:05Z")
		if buckets[t] == nil {
			buckets[t] = make(map[uuid.UUID]struct{})
		}
		buckets[t][sid] = struct{}{}
	}

	out := make([]domain.PivotSeriesPoint, 0, len(buckets))
	for t, sids := range buckets {
		out = append(out, domain.PivotSeriesPoint{T: t, Y: float64(len(sids))})
	}
	return sortMemPivotSeries(out), nil
}

func (m *MemStore) GetSessionDataNumericSeries(ctx context.Context, f store.AnalyticsFilter, pq store.PivotQuery) ([]domain.PivotSeriesPoint, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	pf, err := m.prepareMemPivotLocked(ctx, f, pq, "session")
	if err != nil {
		return nil, err
	}
	metric, err := validateMemNumericMetric(pq.Metric)
	if err != nil {
		return nil, err
	}
	unit, err := resolveMemSeriesUnit(pf)
	if err != nil {
		return nil, err
	}

	type bucketAgg struct {
		sum      float64
		numCount int64
		sessions map[uuid.UUID]struct{}
	}
	buckets := make(map[string]*bucketAgg)
	for sid := range m.filteredSessionIDsLocked(pf) {
		p, ok := m.sessionData[sid][pq.PropertyName]
		if !ok || p.WebsiteID != pf.filter.WebsiteID || p.DataType != store.DataTypeNumber {
			continue
		}
		t, err := formatMemSeriesBucket(p.CreatedAt, pf.loc, unit)
		if err != nil {
			return nil, err
		}
		agg := buckets[t]
		if agg == nil {
			agg = &bucketAgg{sessions: make(map[uuid.UUID]struct{})}
			buckets[t] = agg
		}
		agg.sessions[sid] = struct{}{}
		if p.NumberValue != nil {
			agg.sum += *p.NumberValue
			agg.numCount++
		}
	}

	out := make([]domain.PivotSeriesPoint, 0, len(buckets))
	for t, agg := range buckets {
		var y float64
		switch metric {
		case "sum":
			y = agg.sum
		case "avg":
			if agg.numCount > 0 {
				y = agg.sum / float64(agg.numCount)
			}
		case "count":
			y = float64(len(agg.sessions))
		}
		out = append(out, domain.PivotSeriesPoint{T: t, Y: y})
	}
	return sortMemPivotSeries(out), nil
}

func (m *MemStore) GetSessionDataNumericStats(ctx context.Context, f store.AnalyticsFilter, pq store.PivotQuery) (domain.NumericStats, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	pf, err := m.prepareMemPivotLocked(ctx, f, pq, "session")
	if err != nil {
		return domain.NumericStats{}, err
	}

	var vals []float64
	for sid := range m.filteredSessionIDsLocked(pf) {
		p, ok := m.sessionData[sid][pq.PropertyName]
		if ok && p.WebsiteID == pf.filter.WebsiteID && p.DataType == store.DataTypeNumber && p.NumberValue != nil {
			vals = append(vals, *p.NumberValue)
		}
	}
	return computeMemNumericStats(vals), nil
}

func (m *MemStore) GetSessionDataPropertySeries(ctx context.Context, f store.AnalyticsFilter, pq store.PivotQuery) ([]domain.PivotSeriesPoint, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	pf, err := m.prepareMemPivotLocked(ctx, f, pq, "session")
	if err != nil {
		return nil, err
	}
	unit, err := resolveMemSeriesUnit(pf)
	if err != nil {
		return nil, err
	}

	type bucketKey struct {
		x string
		t string
	}
	buckets := make(map[bucketKey]map[uuid.UUID]struct{})
	for sid := range m.filteredSessionIDsLocked(pf) {
		p, ok := m.sessionData[sid][pq.PropertyName]
		if !ok || p.WebsiteID != pf.filter.WebsiteID || (p.DataType != store.DataTypeString && p.DataType != store.DataTypeBoolean) {
			continue
		}
		x := ""
		if p.StringValue != nil {
			x = *p.StringValue
		}
		t, err := formatMemSeriesBucket(p.CreatedAt, pf.loc, unit)
		if err != nil {
			return nil, err
		}
		bk := bucketKey{x: x, t: t}
		if buckets[bk] == nil {
			buckets[bk] = make(map[uuid.UUID]struct{})
		}
		buckets[bk][sid] = struct{}{}
	}

	out := make([]domain.PivotSeriesPoint, 0, len(buckets))
	for bk, sids := range buckets {
		out = append(out, domain.PivotSeriesPoint{X: bk.x, T: bk.t, Y: float64(len(sids))})
	}
	return sortMemPivotSeries(out), nil
}

// --- ReportStore implementation ---

func cloneFunnel(f domain.Funnel) domain.Funnel {
	if f.Parameters.Steps == nil {
		f.Parameters.Steps = []domain.FunnelStep{}
	} else {
		steps := make([]domain.FunnelStep, len(f.Parameters.Steps))
		for i, s := range f.Parameters.Steps {
			s.Filters = slices.Clone(s.Filters)
			steps[i] = s
		}
		f.Parameters.Steps = steps
	}
	return f
}

func (m *MemStore) ListFunnels(_ context.Context, websiteID uuid.UUID, search string, limit, offset int) ([]domain.Funnel, int, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	limit, offset = normalizeMemListPagination(limit, offset)
	q := strings.ToLower(strings.TrimSpace(search))

	var matched []domain.Funnel
	for _, f := range m.funnels {
		if f.WebsiteID != websiteID {
			continue
		}
		if q != "" && !strings.Contains(strings.ToLower(f.Name), q) {
			continue
		}
		matched = append(matched, cloneFunnel(f))
	}
	sort.Slice(matched, func(i, j int) bool {
		if !matched[i].CreatedAt.Equal(matched[j].CreatedAt) {
			return matched[i].CreatedAt.After(matched[j].CreatedAt)
		}
		if matched[i].Name != matched[j].Name {
			return matched[i].Name < matched[j].Name
		}
		return matched[i].ID.String() < matched[j].ID.String()
	})

	total := len(matched)
	if offset >= total {
		return []domain.Funnel{}, total, nil
	}
	end := min(offset+limit, total)
	return matched[offset:end], total, nil
}

func (m *MemStore) GetFunnel(_ context.Context, websiteID, funnelID uuid.UUID) (domain.Funnel, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	f, ok := m.funnels[funnelID]
	if !ok || f.WebsiteID != websiteID {
		return domain.Funnel{}, domain.ErrNotFound
	}
	return cloneFunnel(f), nil
}

func (m *MemStore) CreateFunnel(_ context.Context, funnel domain.Funnel) (domain.Funnel, error) {
	if strings.TrimSpace(funnel.Name) == "" {
		return domain.Funnel{}, fmt.Errorf("%w: funnel name is required", domain.ErrValidation)
	}
	cleanParams, err := domain.ValidateFunnelParameters(funnel.Parameters)
	if err != nil {
		return domain.Funnel{}, err
	}
	funnel.Parameters = cleanParams

	m.mu.Lock()
	defer m.mu.Unlock()

	if funnel.ID == uuid.Nil {
		funnel.ID = uuid.New()
	}
	now := time.Now().UTC()
	if funnel.CreatedAt.IsZero() {
		funnel.CreatedAt = now
	}
	if funnel.UpdatedAt.IsZero() {
		funnel.UpdatedAt = funnel.CreatedAt
	}
	stored := cloneFunnel(funnel)
	m.funnels[stored.ID] = stored
	return cloneFunnel(stored), nil
}

func (m *MemStore) UpdateFunnel(_ context.Context, funnel domain.Funnel) (domain.Funnel, error) {
	if strings.TrimSpace(funnel.Name) == "" {
		return domain.Funnel{}, fmt.Errorf("%w: funnel name is required", domain.ErrValidation)
	}
	cleanParams, err := domain.ValidateFunnelParameters(funnel.Parameters)
	if err != nil {
		return domain.Funnel{}, err
	}
	funnel.Parameters = cleanParams

	m.mu.Lock()
	defer m.mu.Unlock()

	existing, ok := m.funnels[funnel.ID]
	if !ok || existing.WebsiteID != funnel.WebsiteID {
		return domain.Funnel{}, domain.ErrNotFound
	}
	if funnel.UpdatedAt.IsZero() {
		funnel.UpdatedAt = time.Now().UTC()
	}
	funnel.UserID = existing.UserID
	funnel.CreatedAt = existing.CreatedAt
	stored := cloneFunnel(funnel)
	m.funnels[stored.ID] = stored
	return cloneFunnel(stored), nil
}

func (m *MemStore) DeleteFunnel(_ context.Context, websiteID, funnelID uuid.UUID) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	existing, ok := m.funnels[funnelID]
	if !ok || existing.WebsiteID != websiteID {
		return domain.ErrNotFound
	}
	delete(m.funnels, funnelID)
	return nil
}

func compileMemWildcardMatcher(pattern string) func(string) bool {
	if !strings.Contains(pattern, "*") {
		return func(val string) bool { return val == pattern }
	}
	parts := strings.Split(pattern, "*")
	for i, p := range parts {
		parts[i] = regexp.QuoteMeta(p)
	}
	re := regexp.MustCompile("(?is)^" + strings.Join(parts, ".*") + "$")
	return func(val string) bool { return re.MatchString(val) }
}

func (m *MemStore) matchMemFunnelStepFiltersLocked(ev store.EventEnvelope, filters []domain.FunnelStepFilter) bool {
	if len(filters) == 0 {
		return true
	}
	props := m.eventData[ev.EventID]
	for _, f := range filters {
		lowerNeedle := strings.ToLower(f.Value)
		matched := false
		for _, p := range props {
			if p.Key != f.Property {
				continue
			}
			val := formatMemDataValue(p)
			var ok bool
			switch f.Operator {
			case "", "eq":
				ok = val == f.Value
			case "neq":
				ok = val != f.Value
			case "c":
				ok = strings.Contains(strings.ToLower(val), lowerNeedle)
			case "dnc":
				ok = !strings.Contains(strings.ToLower(val), lowerNeedle)
			}
			if ok {
				matched = true
				break
			}
		}
		if !matched {
			return false
		}
	}
	return true
}

func (m *MemStore) buildMemStepMatcherLocked(stepType, stepValue string, filters []domain.FunnelStepFilter) func(store.EventEnvelope) bool {
	valMatch := compileMemWildcardMatcher(stepValue)
	if stepType == "path" {
		return func(ev store.EventEnvelope) bool {
			return ev.EventType == 1 && valMatch(ev.URLPath)
		}
	}
	return func(ev store.EventEnvelope) bool {
		if ev.EventType != 2 || !valMatch(ev.EventName) {
			return false
		}
		return m.matchMemFunnelStepFiltersLocked(ev, filters)
	}
}

type memFunnelLevelRow struct {
	sessionID uuid.UUID
	eventID   uuid.UUID
	createdAt time.Time
	prevAt    time.Time
	startAt   time.Time
}

func (m *MemStore) computeMemFunnelLevelsLocked(pf memPreparedFilter, params domain.FunnelParameters) ([][]memFunnelLevelRow, error) {
	steps := len(params.Steps)
	matchers := make([]func(store.EventEnvelope) bool, steps)
	for i, step := range params.Steps {
		matchers[i] = m.buildMemStepMatcherLocked(step.Type, step.Value, step.Filters)
	}

	levels := make([][]memFunnelLevelRow, steps)
	level1Sessions := make(map[uuid.UUID]struct{})
	seenLevel1 := make(map[uuid.UUID]struct{})
	for _, ev := range m.events {
		if _, ok := m.eventMatchesLocked(pf, ev); !ok {
			continue
		}
		if !matchers[0](ev) {
			continue
		}
		if _, dup := seenLevel1[ev.EventID]; dup {
			continue
		}
		seenLevel1[ev.EventID] = struct{}{}
		level1Sessions[ev.SessionID] = struct{}{}
		levels[0] = append(levels[0], memFunnelLevelRow{
			sessionID: ev.SessionID,
			eventID:   ev.EventID,
			createdAt: ev.CreatedAt,
			prevAt:    ev.CreatedAt,
			startAt:   ev.CreatedAt,
		})
	}
	if len(levels[0]) == 0 {
		return levels, nil
	}

	eventsBySession := make(map[uuid.UUID][]store.EventEnvelope, len(level1Sessions))
	for _, ev := range m.events {
		if ev.WebsiteID != pf.filter.WebsiteID || (ev.EventType != 1 && ev.EventType != 2) {
			continue
		}
		if ev.CreatedAt.Before(pf.filter.StartAt) || ev.CreatedAt.After(pf.filter.EndAt) {
			continue
		}
		if _, ok := level1Sessions[ev.SessionID]; !ok {
			continue
		}
		eventsBySession[ev.SessionID] = append(eventsBySession[ev.SessionID], ev)
	}

	var nextEventByID map[uuid.UUID]*store.EventEnvelope
	if params.Strict {
		nextEventByID = make(map[uuid.UUID]*store.EventEnvelope)
		for sid, sessEvents := range eventsBySession {
			sort.Slice(sessEvents, func(i, j int) bool {
				if !sessEvents[i].CreatedAt.Equal(sessEvents[j].CreatedAt) {
					return sessEvents[i].CreatedAt.Before(sessEvents[j].CreatedAt)
				}
				if sessEvents[i].EventType != sessEvents[j].EventType {
					return sessEvents[i].EventType > sessEvents[j].EventType
				}
				return sessEvents[i].EventID.String() < sessEvents[j].EventID.String()
			})
			eventsBySession[sid] = sessEvents
			for i := 0; i+1 < len(sessEvents); i++ {
				nextEventByID[sessEvents[i].EventID] = &sessEvents[i+1]
			}
		}
	}

	window := time.Duration(params.Window) * time.Minute
	type nextKey struct {
		sessionID uuid.UUID
		createdAt time.Time
		eventID   uuid.UUID
	}

	for stepIdx := 1; stepIdx < steps; stepIdx++ {
		prev := levels[stepIdx-1]
		if len(prev) == 0 {
			break
		}
		grouped := make(map[nextKey]*memFunnelLevelRow)
		matcher := matchers[stepIdx]

		recordCandidate := func(l memFunnelLevelRow, we store.EventEnvelope) {
			if we.EventID == l.eventID {
				return
			}
			if we.CreatedAt.Before(l.createdAt) || we.CreatedAt.After(l.createdAt.Add(window)) {
				return
			}
			if !matcher(we) {
				return
			}
			k := nextKey{sessionID: we.SessionID, createdAt: we.CreatedAt, eventID: we.EventID}
			existing, ok := grouped[k]
			if !ok {
				grouped[k] = &memFunnelLevelRow{
					sessionID: we.SessionID,
					eventID:   we.EventID,
					createdAt: we.CreatedAt,
					prevAt:    l.createdAt,
					startAt:   l.startAt,
				}
				return
			}
			if l.createdAt.After(existing.prevAt) {
				existing.prevAt = l.createdAt
			}
			if l.startAt.After(existing.startAt) {
				existing.startAt = l.startAt
			}
		}

		if params.Strict {
			for _, l := range prev {
				if nextEv := nextEventByID[l.eventID]; nextEv != nil {
					recordCandidate(l, *nextEv)
				}
			}
		} else {
			for _, l := range prev {
				for _, we := range eventsBySession[l.sessionID] {
					recordCandidate(l, we)
				}
			}
		}

		nextLevel := make([]memFunnelLevelRow, 0, len(grouped))
		for _, r := range grouped {
			nextLevel = append(nextLevel, *r)
		}
		levels[stepIdx] = nextLevel
	}

	return levels, nil
}

func memPercentileDiscInt64(vals []int64, p float64) *int64 {
	if len(vals) == 0 {
		return nil
	}
	sorted := slices.Clone(vals)
	slices.Sort(sorted)
	idx := int(math.Ceil(p*float64(len(sorted)))) - 1
	if idx < 0 {
		idx = 0
	}
	if idx >= len(sorted) {
		idx = len(sorted) - 1
	}
	v := sorted[idx]
	return &v
}

func memPercentileCont(vals []float64, p float64) float64 {
	if len(vals) == 0 {
		return 0
	}
	sorted := slices.Clone(vals)
	sort.Float64s(sorted)
	pos := p * float64(len(sorted)-1)
	lo := int(math.Floor(pos))
	hi := int(math.Ceil(pos))
	frac := pos - float64(lo)
	return sorted[lo]*(1-frac) + sorted[hi]*frac
}

func (m *MemStore) GetFunnelStats(ctx context.Context, params domain.FunnelParameters, filter store.AnalyticsFilter) ([]domain.FunnelStepResult, error) {
	cleanParams, err := domain.ValidateFunnelParameters(params)
	if err != nil {
		return nil, err
	}
	params = cleanParams

	m.mu.RLock()
	defer m.mu.RUnlock()

	pf, err := m.prepareAnalyticsLocked(ctx, filter)
	if err != nil {
		return nil, err
	}
	levels, err := m.computeMemFunnelLevelsLocked(pf, params)
	if err != nil {
		return nil, err
	}

	counts := make([]int64, len(params.Steps))
	for i, lvl := range levels {
		seen := make(map[uuid.UUID]struct{})
		for _, r := range lvl {
			seen[r.sessionID] = struct{}{}
		}
		counts[i] = int64(len(seen))
	}

	out := make([]domain.FunnelStepResult, len(params.Steps))
	firstVisitors := counts[0]
	for i, step := range params.Steps {
		visitors := counts[i]
		var prev int64
		if i > 0 {
			prev = counts[i-1]
		}
		var dropped int64
		var dropoff *float64
		if prev > 0 {
			dropped = prev - visitors
			d := 1.0 - float64(visitors)/float64(prev)
			dropoff = &d
		}
		var remaining float64
		if firstVisitors > 0 {
			remaining = float64(visitors) / float64(firstVisitors)
		}
		out[i] = domain.FunnelStepResult{
			Type:      step.Type,
			Value:     step.Value,
			Filters:   slices.Clone(step.Filters),
			Visitors:  visitors,
			Previous:  prev,
			Dropped:   dropped,
			Dropoff:   dropoff,
			Remaining: remaining,
		}
	}
	return out, nil
}

func (m *MemStore) GetFunnelChart(ctx context.Context, params domain.FunnelParameters, filter store.AnalyticsFilter) ([]domain.FunnelChartPoint, error) {
	cleanParams, err := domain.ValidateFunnelParameters(params)
	if err != nil {
		return nil, err
	}
	params = cleanParams

	m.mu.RLock()
	defer m.mu.RUnlock()

	pf, err := m.prepareAnalyticsLocked(ctx, filter)
	if err != nil {
		return nil, err
	}
	unit, err := resolveMemSeriesUnit(pf)
	if err != nil {
		return nil, err
	}
	levels, err := m.computeMemFunnelLevelsLocked(pf, params)
	if err != nil {
		return nil, err
	}

	starts := make(map[uuid.UUID]time.Time)
	for _, r := range levels[0] {
		if cur, ok := starts[r.sessionID]; !ok || r.createdAt.Before(cur) {
			starts[r.sessionID] = r.createdAt
		}
	}
	converted := make(map[uuid.UUID]bool)
	for _, r := range levels[len(levels)-1] {
		converted[r.sessionID] = true
	}

	type bucket struct {
		entered   int64
		converted int64
	}
	buckets := make(map[string]*bucket)
	for sid, firstAt := range starts {
		t := store.FormatSeriesBucket(firstAt, unit, pf.loc)
		b := buckets[t]
		if b == nil {
			b = &bucket{}
			buckets[t] = b
		}
		b.entered++
		if converted[sid] {
			b.converted++
		}
	}

	out := make([]domain.FunnelChartPoint, 0, len(buckets))
	for t, b := range buckets {
		out = append(out, domain.FunnelChartPoint{
			T:         t,
			Entered:   b.entered,
			Converted: b.converted,
		})
	}
	sort.Slice(out, func(i, j int) bool {
		return out[i].T < out[j].T
	})
	return out, nil
}

func memFunnelBreakdownFieldValue(field string, sess MemSession) string {
	switch field {
	case "device":
		return sess.Device
	case "browser":
		return sess.Browser
	case "os":
		return sess.OS
	case "country":
		return strings.TrimSpace(sess.Country)
	default:
		return ""
	}
}

func (m *MemStore) GetFunnelBreakdown(ctx context.Context, params domain.FunnelParameters, field string, filter store.AnalyticsFilter) ([]domain.FunnelBreakdownRow, error) {
	cleanParams, err := domain.ValidateFunnelParameters(params)
	if err != nil {
		return nil, err
	}
	params = cleanParams
	if !store.IsValidFunnelBreakdownField(field) {
		return nil, fmt.Errorf("%w: unsupported funnel breakdown field %q", domain.ErrValidation, field)
	}

	m.mu.RLock()
	defer m.mu.RUnlock()

	pf, err := m.prepareAnalyticsLocked(ctx, filter)
	if err != nil {
		return nil, err
	}
	levels, err := m.computeMemFunnelLevelsLocked(pf, params)
	if err != nil {
		return nil, err
	}

	sessDim := make(map[uuid.UUID]string)
	dimCounts := make(map[string]int64)
	for _, r := range levels[0] {
		if _, seen := sessDim[r.sessionID]; seen {
			continue
		}
		sess, ok := m.analyticsSessions[r.sessionID]
		if !ok || sess.WebsiteID != pf.filter.WebsiteID {
			continue
		}
		val := memFunnelBreakdownFieldValue(field, sess)
		sessDim[r.sessionID] = val
		dimCounts[val]++
	}

	type dimCount struct {
		name  string
		count int64
	}
	ranked := make([]dimCount, 0, len(dimCounts))
	for name, c := range dimCounts {
		ranked = append(ranked, dimCount{name: name, count: c})
	}
	sort.Slice(ranked, func(i, j int) bool {
		if ranked[i].count != ranked[j].count {
			return ranked[i].count > ranked[j].count
		}
		return ranked[i].name < ranked[j].name
	})
	if len(ranked) > 10 {
		ranked = ranked[:10]
	}

	topSet := make(map[string]bool, len(ranked))
	byName := make(map[string][]int64, len(ranked))
	for _, dc := range ranked {
		topSet[dc.name] = true
		byName[dc.name] = make([]int64, len(params.Steps))
	}

	for stepIdx, lvl := range levels {
		seenInStep := make(map[uuid.UUID]bool)
		for _, r := range lvl {
			if seenInStep[r.sessionID] {
				continue
			}
			seenInStep[r.sessionID] = true
			name, ok := sessDim[r.sessionID]
			if !ok || !topSet[name] {
				continue
			}
			byName[name][stepIdx]++
		}
	}

	out := make([]domain.FunnelBreakdownRow, 0, len(byName))
	for name, visitors := range byName {
		out = append(out, domain.FunnelBreakdownRow{
			Name:     name,
			Visitors: visitors,
		})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Visitors[0] != out[j].Visitors[0] {
			return out[i].Visitors[0] > out[j].Visitors[0]
		}
		return out[i].Name < out[j].Name
	})
	return out, nil
}

func (m *MemStore) GetFunnelTimes(ctx context.Context, params domain.FunnelParameters, filter store.AnalyticsFilter) (domain.FunnelTimesResult, error) {
	cleanParams, err := domain.ValidateFunnelParameters(params)
	if err != nil {
		return domain.FunnelTimesResult{}, err
	}
	params = cleanParams

	m.mu.RLock()
	defer m.mu.RUnlock()

	pf, err := m.prepareAnalyticsLocked(ctx, filter)
	if err != nil {
		return domain.FunnelTimesResult{}, err
	}
	levels, err := m.computeMemFunnelLevelsLocked(pf, params)
	if err != nil {
		return domain.FunnelTimesResult{}, err
	}

	stepMedians := make([]*int64, len(params.Steps))
	for i := 1; i < len(params.Steps); i++ {
		minBySession := make(map[uuid.UUID]int64)
		for _, r := range levels[i] {
			secs := int64(math.Floor(r.createdAt.Sub(r.prevAt).Seconds()))
			if cur, ok := minBySession[r.sessionID]; !ok || secs < cur {
				minBySession[r.sessionID] = secs
			}
		}
		vals := make([]int64, 0, len(minBySession))
		for _, v := range minBySession {
			vals = append(vals, v)
		}
		stepMedians[i] = memPercentileDiscInt64(vals, 0.5)
	}

	totalBySession := make(map[uuid.UUID]int64)
	for _, r := range levels[len(levels)-1] {
		secs := int64(math.Floor(r.createdAt.Sub(r.startAt).Seconds()))
		if cur, ok := totalBySession[r.sessionID]; !ok || secs < cur {
			totalBySession[r.sessionID] = secs
		}
	}
	totalVals := make([]int64, 0, len(totalBySession))
	for _, v := range totalBySession {
		totalVals = append(totalVals, v)
	}

	return domain.FunnelTimesResult{
		Total: memPercentileDiscInt64(totalVals, 0.5),
		Steps: stepMedians,
	}, nil
}

func (m *MemStore) ListGoals(_ context.Context, websiteID uuid.UUID, search string, limit, offset int) ([]domain.Goal, int, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	limit, offset = normalizeMemListPagination(limit, offset)
	q := strings.ToLower(strings.TrimSpace(search))

	var matched []domain.Goal
	for _, g := range m.goals {
		if g.WebsiteID != websiteID {
			continue
		}
		if q != "" && !strings.Contains(strings.ToLower(g.Name), q) {
			continue
		}
		matched = append(matched, g)
	}
	sort.Slice(matched, func(i, j int) bool {
		if !matched[i].CreatedAt.Equal(matched[j].CreatedAt) {
			return matched[i].CreatedAt.After(matched[j].CreatedAt)
		}
		if matched[i].Name != matched[j].Name {
			return matched[i].Name < matched[j].Name
		}
		return matched[i].ID.String() < matched[j].ID.String()
	})

	total := len(matched)
	if offset >= total {
		return []domain.Goal{}, total, nil
	}
	end := min(offset+limit, total)
	return matched[offset:end], total, nil
}

func (m *MemStore) GetGoal(_ context.Context, websiteID, goalID uuid.UUID) (domain.Goal, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	g, ok := m.goals[goalID]
	if !ok || g.WebsiteID != websiteID {
		return domain.Goal{}, domain.ErrNotFound
	}
	return g, nil
}

func (m *MemStore) CreateGoal(_ context.Context, goal domain.Goal) (domain.Goal, error) {
	if strings.TrimSpace(goal.Name) == "" {
		return domain.Goal{}, fmt.Errorf("%w: goal name is required", domain.ErrValidation)
	}
	cleanParams, err := domain.ValidateGoalParameters(goal.Parameters)
	if err != nil {
		return domain.Goal{}, err
	}
	goal.Parameters = cleanParams

	m.mu.Lock()
	defer m.mu.Unlock()

	if goal.ID == uuid.Nil {
		goal.ID = uuid.New()
	}
	now := time.Now().UTC()
	if goal.CreatedAt.IsZero() {
		goal.CreatedAt = now
	}
	if goal.UpdatedAt.IsZero() {
		goal.UpdatedAt = goal.CreatedAt
	}
	m.goals[goal.ID] = goal
	return goal, nil
}

func (m *MemStore) UpdateGoal(_ context.Context, goal domain.Goal) (domain.Goal, error) {
	if strings.TrimSpace(goal.Name) == "" {
		return domain.Goal{}, fmt.Errorf("%w: goal name is required", domain.ErrValidation)
	}
	cleanParams, err := domain.ValidateGoalParameters(goal.Parameters)
	if err != nil {
		return domain.Goal{}, err
	}
	goal.Parameters = cleanParams

	m.mu.Lock()
	defer m.mu.Unlock()

	existing, ok := m.goals[goal.ID]
	if !ok || existing.WebsiteID != goal.WebsiteID {
		return domain.Goal{}, domain.ErrNotFound
	}
	if goal.UpdatedAt.IsZero() {
		goal.UpdatedAt = time.Now().UTC()
	}
	goal.UserID = existing.UserID
	goal.CreatedAt = existing.CreatedAt
	m.goals[goal.ID] = goal
	return goal, nil
}

func (m *MemStore) DeleteGoal(_ context.Context, websiteID, goalID uuid.UUID) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	existing, ok := m.goals[goalID]
	if !ok || existing.WebsiteID != websiteID {
		return domain.ErrNotFound
	}
	delete(m.goals, goalID)
	return nil
}

func memStripEventTypePredicates(preds []store.FilterPredicate) []store.FilterPredicate {
	if len(preds) == 0 {
		return nil
	}
	out := make([]store.FilterPredicate, 0, len(preds))
	for _, p := range preds {
		if p.Field == "eventType" {
			continue
		}
		out = append(out, p)
	}
	return out
}

type memGoalData struct {
	pf         memPreparedFilter
	visitFirst map[uuid.UUID]time.Time
	goalFirst  map[uuid.UUID]time.Time
	goalCount  int64
}

func (m *MemStore) computeMemGoalDataLocked(ctx context.Context, params domain.GoalParameters, filter store.AnalyticsFilter) (memGoalData, error) {
	cleanParams, err := domain.ValidateGoalParameters(params)
	if err != nil {
		return memGoalData{}, err
	}
	params = cleanParams

	visitsFilter := filter
	visitsFilter.Predicates = memStripEventTypePredicates(filter.Predicates)
	visitsPF, err := m.prepareAnalyticsLocked(ctx, visitsFilter)
	if err != nil {
		return memGoalData{}, err
	}
	goalPF, err := m.prepareAnalyticsLocked(ctx, filter)
	if err != nil {
		return memGoalData{}, err
	}

	matcher := m.buildMemStepMatcherLocked(params.Type, params.Value, nil)
	visitFirst := make(map[uuid.UUID]time.Time)
	goalFirst := make(map[uuid.UUID]time.Time)
	var goalCount int64

	for _, ev := range m.events {
		if _, ok := m.eventMatchesLocked(visitsPF, ev); ok {
			if cur, exists := visitFirst[ev.SessionID]; !exists || ev.CreatedAt.Before(cur) {
				visitFirst[ev.SessionID] = ev.CreatedAt
			}
		}
		if _, ok := m.eventMatchesLocked(goalPF, ev); ok && matcher(ev) {
			goalCount++
			if cur, exists := goalFirst[ev.SessionID]; !exists || ev.CreatedAt.Before(cur) {
				goalFirst[ev.SessionID] = ev.CreatedAt
			}
		}
	}

	return memGoalData{
		pf:         goalPF,
		visitFirst: visitFirst,
		goalFirst:  goalFirst,
		goalCount:  goalCount,
	}, nil
}

func (m *MemStore) GetGoalStats(ctx context.Context, params domain.GoalParameters, filter store.AnalyticsFilter) (domain.GoalStats, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	gd, err := m.computeMemGoalDataLocked(ctx, params, filter)
	if err != nil {
		return domain.GoalStats{}, err
	}
	return domain.GoalStats{
		Num:   int64(len(gd.goalFirst)),
		Total: int64(len(gd.visitFirst)),
	}, nil
}

func (m *MemStore) GetGoalSummary(ctx context.Context, params domain.GoalParameters, filter store.AnalyticsFilter) (domain.GoalSummary, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	gd, err := m.computeMemGoalDataLocked(ctx, params, filter)
	if err != nil {
		return domain.GoalSummary{}, err
	}
	var diffs []int64
	for sid, reachedAt := range gd.goalFirst {
		if startAt, ok := gd.visitFirst[sid]; ok {
			diffs = append(diffs, int64(math.Floor(reachedAt.Sub(startAt).Seconds())))
		}
	}
	return domain.GoalSummary{
		Completions: gd.goalCount,
		Median:      memPercentileDiscInt64(diffs, 0.5),
	}, nil
}

func (m *MemStore) GetGoalChart(ctx context.Context, params domain.GoalParameters, filter store.AnalyticsFilter) ([]domain.GoalChartPoint, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	gd, err := m.computeMemGoalDataLocked(ctx, params, filter)
	if err != nil {
		return nil, err
	}
	unit, err := resolveMemSeriesUnit(gd.pf)
	if err != nil {
		return nil, err
	}

	type bucket struct {
		entered   int64
		converted int64
	}
	buckets := make(map[string]*bucket)
	for sid, firstAt := range gd.visitFirst {
		t := store.FormatSeriesBucket(firstAt, unit, gd.pf.loc)
		b := buckets[t]
		if b == nil {
			b = &bucket{}
			buckets[t] = b
		}
		b.entered++
		if _, ok := gd.goalFirst[sid]; ok {
			b.converted++
		}
	}

	out := make([]domain.GoalChartPoint, 0, len(buckets))
	for t, b := range buckets {
		out = append(out, domain.GoalChartPoint{
			T:         t,
			Entered:   b.entered,
			Converted: b.converted,
		})
	}
	sort.Slice(out, func(i, j int) bool {
		return out[i].T < out[j].T
	})
	return out, nil
}

func (m *MemStore) GetGoalBreakdown(ctx context.Context, params domain.GoalParameters, field string, filter store.AnalyticsFilter) ([]domain.GoalBreakdownRow, error) {
	if !store.IsValidFunnelBreakdownField(field) {
		return nil, fmt.Errorf("%w: unsupported goal breakdown field %q", domain.ErrValidation, field)
	}

	m.mu.RLock()
	defer m.mu.RUnlock()

	gd, err := m.computeMemGoalDataLocked(ctx, params, filter)
	if err != nil {
		return nil, err
	}

	type agg struct {
		visitors  int64
		converted int64
	}
	byName := make(map[string]*agg)
	for sid := range gd.visitFirst {
		sess, ok := m.analyticsSessions[sid]
		if !ok || sess.WebsiteID != gd.pf.filter.WebsiteID {
			continue
		}
		name := memFunnelBreakdownFieldValue(field, sess)
		a := byName[name]
		if a == nil {
			a = &agg{}
			byName[name] = a
		}
		a.visitors++
		if _, ok := gd.goalFirst[sid]; ok {
			a.converted++
		}
	}

	out := make([]domain.GoalBreakdownRow, 0, len(byName))
	for name, a := range byName {
		out = append(out, domain.GoalBreakdownRow{
			Name:      name,
			Visitors:  a.visitors,
			Converted: a.converted,
		})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Visitors != out[j].Visitors {
			return out[i].Visitors > out[j].Visitors
		}
		return out[i].Name < out[j].Name
	})
	if len(out) > 10 {
		out = out[:10]
	}
	return out, nil
}

func memCombineSequentialDuplicates(items []string) []string {
	if len(items) == 0 {
		return []string{}
	}
	out := make([]string, 0, len(items))
	for _, item := range items {
		if len(out) == 0 || out[len(out)-1] != item {
			out = append(out, item)
		}
	}
	return out
}

func (m *MemStore) GetJourney(ctx context.Context, steps int, startStep, endStep string, filter store.AnalyticsFilter) ([]domain.JourneyStepSequence, error) {
	if steps < 2 || steps > 7 {
		return nil, fmt.Errorf("%w: journey steps must be between 2 and 7", domain.ErrValidation)
	}

	m.mu.RLock()
	defer m.mu.RUnlock()

	pf, err := m.prepareAnalyticsLocked(ctx, filter)
	if err != nil {
		return nil, err
	}

	byVisit := make(map[uuid.UUID][]store.EventEnvelope)
	for _, ev := range m.events {
		if _, ok := m.eventMatchesLocked(pf, ev); !ok {
			continue
		}
		byVisit[ev.VisitID] = append(byVisit[ev.VisitID], ev)
	}

	type seqEntry struct {
		items []string
		count int64
	}
	counts := make(map[string]*seqEntry)
	for _, evs := range byVisit {
		sort.Slice(evs, func(i, j int) bool {
			if !evs[i].CreatedAt.Equal(evs[j].CreatedAt) {
				return evs[i].CreatedAt.Before(evs[j].CreatedAt)
			}
			return evs[i].EventID.String() < evs[j].EventID.String()
		})
		n := min(len(evs), steps)
		rawItems := make([]string, n)
		for i := 0; i < n; i++ {
			if evs[i].EventName != "" {
				rawItems[i] = evs[i].EventName
			} else {
				rawItems[i] = evs[i].URLPath
			}
		}
		if startStep != "" && (len(rawItems) == 0 || rawItems[0] != startStep) {
			continue
		}
		if endStep != "" && (len(rawItems) == 0 || rawItems[len(rawItems)-1] != endStep) {
			continue
		}
		key := strings.Join(rawItems, "\x00")
		entry, ok := counts[key]
		if !ok {
			counts[key] = &seqEntry{items: rawItems, count: 1}
		} else {
			entry.count++
		}
	}

	sorted := make([]seqEntry, 0, len(counts))
	for _, e := range counts {
		sorted = append(sorted, *e)
	}
	sort.Slice(sorted, func(i, j int) bool {
		if sorted[i].count != sorted[j].count {
			return sorted[i].count > sorted[j].count
		}
		return strings.Join(sorted[i].items, "\x00") < strings.Join(sorted[j].items, "\x00")
	})
	if len(sorted) > 100 {
		sorted = sorted[:100]
	}

	out := make([]domain.JourneyStepSequence, 0, len(sorted))
	for _, e := range sorted {
		out = append(out, domain.JourneyStepSequence{
			Items: memCombineSequentialDuplicates(e.items),
			Count: e.count,
		})
	}
	return out, nil
}

func (m *MemStore) GetRetention(ctx context.Context, filter store.AnalyticsFilter) ([]domain.RetentionRow, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	pf, err := m.prepareAnalyticsLocked(ctx, filter)
	if err != nil {
		return nil, err
	}

	cohortDayBySession := make(map[uuid.UUID]time.Time)
	for _, ev := range m.events {
		if _, ok := m.eventMatchesLocked(pf, ev); !ok {
			continue
		}
		local := ev.CreatedAt.In(pf.loc)
		day := time.Date(local.Year(), local.Month(), local.Day(), 0, 0, 0, 0, time.UTC)
		if cur, ok := cohortDayBySession[ev.SessionID]; !ok || day.Before(cur) {
			cohortDayBySession[ev.SessionID] = day
		}
	}

	cohortSize := make(map[time.Time]int64)
	for _, day := range cohortDayBySession {
		cohortSize[day]++
	}

	type cellKey struct {
		cohortDay time.Time
		dayNum    int
	}
	seenActivity := make(map[cellKey]map[uuid.UUID]struct{})
	for _, ev := range m.events {
		if ev.WebsiteID != pf.filter.WebsiteID || ev.EventType == 5 {
			continue
		}
		if ev.CreatedAt.Before(pf.filter.StartAt) || ev.CreatedAt.After(pf.filter.EndAt) {
			continue
		}
		cohortDay, ok := cohortDayBySession[ev.SessionID]
		if !ok {
			continue
		}
		local := ev.CreatedAt.In(pf.loc)
		actDay := time.Date(local.Year(), local.Month(), local.Day(), 0, 0, 0, 0, time.UTC)
		dayNum := int(math.Round(actDay.Sub(cohortDay).Hours() / 24.0))
		if dayNum < 0 || dayNum > 31 {
			continue
		}
		ck := cellKey{cohortDay: cohortDay, dayNum: dayNum}
		if seenActivity[ck] == nil {
			seenActivity[ck] = make(map[uuid.UUID]struct{})
		}
		seenActivity[ck][ev.SessionID] = struct{}{}
	}

	out := make([]domain.RetentionRow, 0, len(seenActivity))
	for ck, sessions := range seenActivity {
		totalVisitors := cohortSize[ck.cohortDay]
		retVisitors := int64(len(sessions))
		var pct float64
		if totalVisitors > 0 {
			pct = float64(retVisitors) * 100.0 / float64(totalVisitors)
		}
		out = append(out, domain.RetentionRow{
			Date:           ck.cohortDay.Format("2006-01-02T15:04:05Z"),
			Day:            ck.dayNum,
			Visitors:       totalVisitors,
			ReturnVisitors: retVisitors,
			Percentage:     pct,
		})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Date != out[j].Date {
			return out[i].Date < out[j].Date
		}
		return out[i].Day < out[j].Day
	})
	return out, nil
}

func memBreakdownFieldValue(field string, ev store.EventEnvelope, sess MemSession) string {
	switch field {
	case "path":
		return ev.URLPath
	case "referrer":
		return ev.ReferrerDomain
	case "title":
		return ev.PageTitle
	case "query":
		return ev.URLQuery
	case "tag":
		return ev.Tag
	case "hostname":
		return ev.Hostname
	case "event":
		return ev.EventName
	case "utmSource":
		return ev.UTMSource
	case "utmMedium":
		return ev.UTMMedium
	case "utmCampaign":
		return ev.UTMCampaign
	case "utmContent":
		return ev.UTMContent
	case "utmTerm":
		return ev.UTMTerm
	case "os":
		return sess.OS
	case "browser":
		return sess.Browser
	case "device":
		return sess.Device
	case "country":
		return strings.TrimSpace(sess.Country)
	case "region":
		return sess.Region
	case "city":
		return sess.City
	case "distinctId":
		return sess.DistinctID
	case "language":
		return memLeft2Lower(sess.Language)
	default:
		return ""
	}
}

func (m *MemStore) GetBreakdown(ctx context.Context, fields []string, filter store.AnalyticsFilter) ([]domain.BreakdownRow, error) {
	if len(fields) == 0 {
		return nil, fmt.Errorf("%w: at least one breakdown field is required", domain.ErrValidation)
	}
	dedupFields := make([]string, 0, len(fields))
	seen := make(map[string]bool, len(fields))
	needSession := false
	for _, f := range fields {
		if !store.IsValidBreakdownField(f) {
			return nil, fmt.Errorf("%w: unsupported breakdown field %q", domain.ErrValidation, f)
		}
		if seen[f] {
			continue
		}
		seen[f] = true
		dedupFields = append(dedupFields, f)
		if store.IsSessionMetric(f) {
			needSession = true
		}
	}

	m.mu.RLock()
	defer m.mu.RUnlock()

	pf, err := m.prepareAnalyticsLocked(ctx, filter)
	if err != nil {
		return nil, err
	}

	type visitGroupKey struct {
		tuple     string
		sessionID uuid.UUID
		visitID   uuid.UUID
	}
	type visitGroupAgg struct {
		vals           []string
		views          int64
		minTime        time.Time
		maxTime        time.Time
		hasCustomEvent bool
	}
	byVisitGroup := make(map[visitGroupKey]*visitGroupAgg)

	for _, ev := range m.events {
		sess, ok := m.eventMatchesLocked(pf, ev)
		if !ok {
			continue
		}
		if needSession && sess.SessionID == uuid.Nil {
			continue
		}
		vals := make([]string, len(dedupFields))
		for i, f := range dedupFields {
			vals[i] = memBreakdownFieldValue(f, ev, sess)
		}
		tupleKey := strings.Join(vals, "\x00")
		vgk := visitGroupKey{tuple: tupleKey, sessionID: ev.SessionID, visitID: ev.VisitID}
		agg, exists := byVisitGroup[vgk]
		if !exists {
			agg = &visitGroupAgg{
				vals:    vals,
				minTime: ev.CreatedAt,
				maxTime: ev.CreatedAt,
			}
			byVisitGroup[vgk] = agg
		} else {
			if ev.CreatedAt.Before(agg.minTime) {
				agg.minTime = ev.CreatedAt
			}
			if ev.CreatedAt.After(agg.maxTime) {
				agg.maxTime = ev.CreatedAt
			}
		}
		if ev.EventType == 2 {
			agg.hasCustomEvent = true
		} else {
			agg.views++
		}
	}

	type dimAgg struct {
		vals      []string
		views     int64
		visitors  map[uuid.UUID]struct{}
		visits    map[uuid.UUID]struct{}
		bounces   int64
		totalTime int64
	}
	byTuple := make(map[string]*dimAgg)
	for vgk, agg := range byVisitGroup {
		if agg.views == 0 {
			continue
		}
		da, exists := byTuple[vgk.tuple]
		if !exists {
			da = &dimAgg{
				vals:     agg.vals,
				visitors: make(map[uuid.UUID]struct{}),
				visits:   make(map[uuid.UUID]struct{}),
			}
			byTuple[vgk.tuple] = da
		}
		da.views += agg.views
		da.visitors[vgk.sessionID] = struct{}{}
		da.visits[vgk.visitID] = struct{}{}
		if !pf.filter.ExcludeBounce && agg.views == 1 && !agg.hasCustomEvent {
			da.bounces++
		}
		da.totalTime += int64(math.Floor(agg.maxTime.Sub(agg.minTime).Seconds()))
	}

	out := make([]domain.BreakdownRow, 0, len(byTuple))
	for _, da := range byTuple {
		fieldMap := make(map[string]string, len(dedupFields))
		for i, f := range dedupFields {
			fieldMap[f] = da.vals[i]
		}
		out = append(out, domain.BreakdownRow{
			Fields:    fieldMap,
			Views:     da.views,
			Visitors:  int64(len(da.visitors)),
			Visits:    int64(len(da.visits)),
			Bounces:   da.bounces,
			TotalTime: da.totalTime,
		})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Visitors != out[j].Visitors {
			return out[i].Visitors > out[j].Visitors
		}
		if out[i].Views != out[j].Views {
			return out[i].Views > out[j].Views
		}
		for _, f := range dedupFields {
			if out[i].Fields[f] != out[j].Fields[f] {
				return out[i].Fields[f] < out[j].Fields[f]
			}
		}
		return false
	})
	if len(out) > 500 {
		out = out[:500]
	}
	return out, nil
}

func memPaidAdProvider(ev store.EventEnvelope) string {
	switch {
	case ev.GCLID != "":
		return "Google Ads"
	case ev.FBCLID != "":
		return "Facebook / Meta"
	case ev.MSCLKID != "":
		return "Microsoft Ads"
	case ev.TTCLID != "":
		return "TikTok Ads"
	case ev.LIFatID != "":
		return "LinkedIn Ads"
	case ev.TWCLID != "":
		return "Twitter Ads (X)"
	default:
		return ""
	}
}

func topMemAttributionMetrics(counts map[string]map[uuid.UUID]struct{}, limit int) []domain.AttributionMetric {
	out := make([]domain.AttributionMetric, 0, len(counts))
	for name, sessions := range counts {
		out = append(out, domain.AttributionMetric{
			Name:  name,
			Value: int64(len(sessions)),
		})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Value != out[j].Value {
			return out[i].Value > out[j].Value
		}
		return out[i].Name < out[j].Name
	})
	if limit > 0 && len(out) > limit {
		out = out[:limit]
	}
	return out
}

func (m *MemStore) GetAttribution(ctx context.Context, model, stepType, stepValue string, filter store.AnalyticsFilter) (domain.AttributionResult, error) {
	if model == "" {
		model = "first-click"
	}
	if model != "first-click" && model != "last-click" {
		return domain.AttributionResult{}, fmt.Errorf("%w: unsupported attribution model %q", domain.ErrValidation, model)
	}
	if stepType != "path" && stepType != "event" {
		return domain.AttributionResult{}, fmt.Errorf("%w: unsupported attribution step type %q", domain.ErrValidation, stepType)
	}
	if stepValue == "" {
		return domain.AttributionResult{}, fmt.Errorf("%w: attribution step value is required", domain.ErrValidation)
	}

	m.mu.RLock()
	defer m.mu.RUnlock()

	pf, err := m.prepareAnalyticsLocked(ctx, filter)
	if err != nil {
		return domain.AttributionResult{}, err
	}

	maxDTBySession := make(map[uuid.UUID]time.Time)
	totalVisitors := make(map[uuid.UUID]struct{})
	totalVisits := make(map[uuid.UUID]struct{})
	var totalPageviews int64

	for _, ev := range m.events {
		if _, ok := m.eventMatchesLocked(pf, ev); !ok {
			continue
		}
		if stepType == "path" {
			if ev.EventType != 1 || ev.URLPath != stepValue {
				continue
			}
		} else {
			if ev.EventType != 2 || ev.EventName != stepValue {
				continue
			}
		}
		totalPageviews++
		totalVisitors[ev.SessionID] = struct{}{}
		totalVisits[ev.VisitID] = struct{}{}
		if cur, ok := maxDTBySession[ev.SessionID]; !ok || ev.CreatedAt.After(cur) {
			maxDTBySession[ev.SessionID] = ev.CreatedAt
		}
	}

	modelDTBySession := make(map[uuid.UUID]time.Time, len(maxDTBySession))
	for _, ev := range m.events {
		if ev.WebsiteID != pf.filter.WebsiteID || ev.EventType == 5 {
			continue
		}
		if ev.CreatedAt.Before(pf.filter.StartAt) || ev.CreatedAt.After(pf.filter.EndAt) {
			continue
		}
		maxDT, ok := maxDTBySession[ev.SessionID]
		if !ok {
			continue
		}
		if model == "last-click" {
			if !ev.CreatedAt.Before(maxDT) {
				continue
			}
			if cur, exists := modelDTBySession[ev.SessionID]; !exists || ev.CreatedAt.After(cur) {
				modelDTBySession[ev.SessionID] = ev.CreatedAt
			}
		} else {
			if cur, exists := modelDTBySession[ev.SessionID]; !exists || ev.CreatedAt.Before(cur) {
				modelDTBySession[ev.SessionID] = ev.CreatedAt
			}
		}
	}

	addMetric := func(dst map[string]map[uuid.UUID]struct{}, name string, sid uuid.UUID) {
		if name == "" {
			return
		}
		if dst[name] == nil {
			dst[name] = make(map[uuid.UUID]struct{})
		}
		dst[name][sid] = struct{}{}
	}

	referrers := make(map[string]map[uuid.UUID]struct{})
	paidAds := make(map[string]map[uuid.UUID]struct{})
	utmSource := make(map[string]map[uuid.UUID]struct{})
	utmMedium := make(map[string]map[uuid.UUID]struct{})
	utmCampaign := make(map[string]map[uuid.UUID]struct{})
	utmContent := make(map[string]map[uuid.UUID]struct{})
	utmTerm := make(map[string]map[uuid.UUID]struct{})

	for _, ev := range m.events {
		if ev.WebsiteID != pf.filter.WebsiteID {
			continue
		}
		if ev.CreatedAt.Before(pf.filter.StartAt) || ev.CreatedAt.After(pf.filter.EndAt) {
			continue
		}
		targetDT, ok := modelDTBySession[ev.SessionID]
		if !ok || !ev.CreatedAt.Equal(targetDT) {
			continue
		}
		if ev.ReferrerDomain != "" && ev.ReferrerDomain != memStripWWW(ev.Hostname) {
			addMetric(referrers, ev.ReferrerDomain, ev.SessionID)
		}
		if provider := memPaidAdProvider(ev); provider != "" {
			addMetric(paidAds, provider, ev.SessionID)
		}
		addMetric(utmSource, ev.UTMSource, ev.SessionID)
		addMetric(utmMedium, ev.UTMMedium, ev.SessionID)
		addMetric(utmCampaign, ev.UTMCampaign, ev.SessionID)
		addMetric(utmContent, ev.UTMContent, ev.SessionID)
		addMetric(utmTerm, ev.UTMTerm, ev.SessionID)
	}

	return domain.AttributionResult{
		Referrer:    topMemAttributionMetrics(referrers, 20),
		PaidAds:     topMemAttributionMetrics(paidAds, 20),
		UTMSource:   topMemAttributionMetrics(utmSource, 20),
		UTMMedium:   topMemAttributionMetrics(utmMedium, 20),
		UTMCampaign: topMemAttributionMetrics(utmCampaign, 20),
		UTMContent:  topMemAttributionMetrics(utmContent, 20),
		UTMTerm:     topMemAttributionMetrics(utmTerm, 20),
		Total: domain.AttributionTotal{
			Pageviews: totalPageviews,
			Visitors:  int64(len(totalVisitors)),
			Visits:    int64(len(totalVisits)),
		},
	}, nil
}

func (m *MemStore) GetUTMMetrics(ctx context.Context, utmType string, filter store.AnalyticsFilter) ([]domain.UTMMetric, error) {
	if !store.IsValidUTMType(utmType) {
		return nil, fmt.Errorf("%w: unsupported UTM type %q", domain.ErrValidation, utmType)
	}

	m.mu.RLock()
	defer m.mu.RUnlock()

	pf, err := m.prepareAnalyticsLocked(ctx, filter)
	if err != nil {
		return nil, err
	}

	counts := make(map[string]int64)
	for _, ev := range m.events {
		if ev.EventType != 1 {
			continue
		}
		if _, ok := m.eventMatchesLocked(pf, ev); !ok {
			continue
		}
		var val string
		switch utmType {
		case "utm_source":
			val = ev.UTMSource
		case "utm_medium":
			val = ev.UTMMedium
		case "utm_campaign":
			val = ev.UTMCampaign
		case "utm_term":
			val = ev.UTMTerm
		case "utm_content":
			val = ev.UTMContent
		}
		if val == "" {
			continue
		}
		counts[val]++
	}

	out := make([]domain.UTMMetric, 0, len(counts))
	for utm, views := range counts {
		out = append(out, domain.UTMMetric{UTM: utm, Views: views})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Views != out[j].Views {
			return out[i].Views > out[j].Views
		}
		return out[i].UTM < out[j].UTM
	})
	if len(out) > 50 {
		out = out[:50]
	}
	return out, nil
}

func normalizeMemCurrency(currency string) (string, error) {
	c := strings.ToUpper(strings.TrimSpace(currency))
	if c == "" {
		return "USD", nil
	}
	if len(c) > 10 {
		return "", fmt.Errorf("%w: currency code too long", domain.ErrValidation)
	}
	return c, nil
}

func (m *MemStore) filteredRevenueDataLocked(ctx context.Context, currency string, filter store.AnalyticsFilter) (string, memPreparedFilter, map[uuid.UUID]struct{}, []MemRevenue, error) {
	normCur, err := normalizeMemCurrency(currency)
	if err != nil {
		return "", memPreparedFilter{}, nil, nil, err
	}
	pf, err := m.prepareAnalyticsLocked(ctx, filter)
	if err != nil {
		return "", memPreparedFilter{}, nil, nil, err
	}

	filteredSessions := make(map[uuid.UUID]struct{})
	for _, ev := range m.events {
		if _, ok := m.eventMatchesLocked(pf, ev); ok {
			filteredSessions[ev.SessionID] = struct{}{}
		}
	}

	var matched []MemRevenue
	for _, rev := range m.revenues {
		if rev.WebsiteID != pf.filter.WebsiteID {
			continue
		}
		if rev.CreatedAt.Before(pf.filter.StartAt) || rev.CreatedAt.After(pf.filter.EndAt) {
			continue
		}
		if strings.ToUpper(rev.Currency) != normCur {
			continue
		}
		if _, ok := filteredSessions[rev.SessionID]; !ok {
			continue
		}
		matched = append(matched, rev)
	}
	return normCur, pf, filteredSessions, matched, nil
}

func (m *MemStore) GetRevenueStats(ctx context.Context, currency string, filter store.AnalyticsFilter) (domain.RevenueStats, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	_, _, filteredSessions, matched, err := m.filteredRevenueDataLocked(ctx, currency, filter)
	if err != nil {
		return domain.RevenueStats{}, err
	}

	var sum float64
	var count int64
	uniqueBuyers := make(map[uuid.UUID]struct{})
	for _, rev := range matched {
		sum += rev.Amount
		if rev.Amount > 0 {
			count++
		}
		uniqueBuyers[rev.SessionID] = struct{}{}
	}

	out := domain.RevenueStats{
		Sum:         sum,
		Count:       count,
		UniqueCount: int64(len(uniqueBuyers)),
	}
	// Umami v3.5 revenue semantics: Sum includes refunds; Count counts positive orders (revenue > 0);
	// Average (AOV) divides net Sum by positive order Count; ARPU divides Sum by all filtered sessions.
	if out.Count > 0 {
		out.Average = out.Sum / float64(out.Count)
	}
	if len(filteredSessions) > 0 {
		out.ARPU = out.Sum / float64(len(filteredSessions))
	}
	return out, nil
}

func (m *MemStore) GetRevenueChart(ctx context.Context, currency string, filter store.AnalyticsFilter) ([]domain.RevenueChartPoint, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	_, pf, _, matched, err := m.filteredRevenueDataLocked(ctx, currency, filter)
	if err != nil {
		return nil, err
	}
	unit, err := resolveMemSeriesUnit(pf)
	if err != nil {
		return nil, err
	}

	type bucketKey struct {
		x string
		t string
	}
	type bucketAgg struct {
		y     float64
		count int64
	}
	buckets := make(map[bucketKey]*bucketAgg)
	for _, rev := range matched {
		t := store.FormatSeriesBucket(rev.CreatedAt, unit, pf.loc)
		k := bucketKey{x: rev.EventName, t: t}
		b := buckets[k]
		if b == nil {
			b = &bucketAgg{}
			buckets[k] = b
		}
		b.y += rev.Amount
		if rev.Amount > 0 {
			b.count++
		}
	}

	out := make([]domain.RevenueChartPoint, 0, len(buckets))
	for k, b := range buckets {
		out = append(out, domain.RevenueChartPoint{
			X:     k.x,
			T:     k.t,
			Count: b.count,
			Y:     b.y,
		})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].T != out[j].T {
			return out[i].T < out[j].T
		}
		return out[i].X < out[j].X
	})
	return out, nil
}

var memRevenueAttributionFields = map[string]bool{
	"referrer":    true,
	"domain":      true,
	"query":       true,
	"utmSource":   true,
	"utmMedium":   true,
	"utmCampaign": true,
	"utmContent":  true,
	"utmTerm":     true,
}

func (m *MemStore) GetRevenueMetrics(ctx context.Context, currency, metricType string, filter store.AnalyticsFilter) ([]domain.RevenueMetricRow, error) {
	if !store.IsValidRevenueMetricType(metricType) {
		return nil, fmt.Errorf("%w: unsupported revenue metric type %q", domain.ErrValidation, metricType)
	}

	m.mu.RLock()
	defer m.mu.RUnlock()

	_, pf, _, matched, err := m.filteredRevenueDataLocked(ctx, currency, filter)
	if err != nil {
		return nil, err
	}

	switch metricType {
	case "country", "region":
		type groupKey struct {
			name    string
			country string
		}
		sums := make(map[groupKey]float64)
		for _, rev := range matched {
			sess, ok := m.analyticsSessions[rev.SessionID]
			if !ok || sess.WebsiteID != pf.filter.WebsiteID {
				continue
			}
			country := strings.TrimSpace(sess.Country)
			gk := groupKey{name: country}
			if metricType == "region" {
				gk = groupKey{name: sess.Region, country: country}
			}
			sums[gk] += rev.Amount
		}
		out := make([]domain.RevenueMetricRow, 0, len(sums))
		for gk, val := range sums {
			out = append(out, domain.RevenueMetricRow{
				Name:    gk.name,
				Country: gk.country,
				Value:   val,
			})
		}
		sort.Slice(out, func(i, j int) bool {
			if out[i].Value != out[j].Value {
				return out[i].Value > out[j].Value
			}
			if out[i].Country != out[j].Country {
				return out[i].Country < out[j].Country
			}
			return out[i].Name < out[j].Name
		})
		return out, nil

	case "referrer", "channel":
		sessionRev := make(map[uuid.UUID]float64)
		for _, rev := range matched {
			sessionRev[rev.SessionID] += rev.Amount
		}
		var attrPreds []store.FilterPredicate
		for _, p := range pf.filter.Predicates {
			if memRevenueAttributionFields[p.Field] {
				attrPreds = append(attrPreds, p)
			}
		}
		compiledAttr, err := compilePredicates(attrPreds, pf.filter.Match)
		if err != nil {
			return nil, err
		}

		type rankedEv struct {
			rank int
			ev   store.EventEnvelope
		}
		firstEv := make(map[uuid.UUID]rankedEv)
		for _, ev := range m.events {
			if ev.WebsiteID != pf.filter.WebsiteID || ev.EventType == 5 {
				continue
			}
			if ev.CreatedAt.Before(pf.filter.StartAt) || ev.CreatedAt.After(pf.filter.EndAt) {
				continue
			}
			if _, ok := sessionRev[ev.SessionID]; !ok {
				continue
			}
			rank := 0
			if len(compiledAttr) > 0 {
				sess, hasSess := m.analyticsSessions[ev.SessionID]
				if !matchCompiledPredicates(compiledAttr, pf.filter.Match, ev, sess, hasSess) {
					rank = 1
				}
			}
			cur, exists := firstEv[ev.SessionID]
			if !exists || rank < cur.rank ||
				(rank == cur.rank && (ev.CreatedAt.Before(cur.ev.CreatedAt) ||
					(ev.CreatedAt.Equal(cur.ev.CreatedAt) && ev.EventID.String() < cur.ev.EventID.String()))) {
				firstEv[ev.SessionID] = rankedEv{rank: rank, ev: ev}
			}
		}

		sums := make(map[string]float64)
		for sid, revVal := range sessionRev {
			chosen, ok := firstEv[sid]
			if !ok {
				continue
			}
			var name string
			if metricType == "referrer" {
				name = chosen.ev.ReferrerDomain
			} else {
				name = store.ClassifyChannel(
					chosen.ev.ReferrerDomain,
					chosen.ev.URLQuery,
					chosen.ev.UTMMedium,
					chosen.ev.UTMSource,
					chosen.ev.Hostname,
				)
				if name == "" {
					name = "direct"
				}
			}
			sums[name] += revVal
		}
		out := make([]domain.RevenueMetricRow, 0, len(sums))
		for name, val := range sums {
			out = append(out, domain.RevenueMetricRow{Name: name, Value: val})
		}
		sort.Slice(out, func(i, j int) bool {
			if out[i].Value != out[j].Value {
				return out[i].Value > out[j].Value
			}
			return out[i].Name < out[j].Name
		})
		return out, nil
	}

	return []domain.RevenueMetricRow{}, nil
}

func (m *MemStore) ListRevenueSessions(ctx context.Context, currency string, filter store.AnalyticsFilter, page, pageSize, maxResults int) ([]domain.WebsiteSessionRow, int, bool, error) {
	normCur, err := normalizeMemCurrency(currency)
	if err != nil {
		return nil, 0, false, err
	}

	m.mu.RLock()
	defer m.mu.RUnlock()

	filter.ExcludeBounce = false
	pf, err := m.prepareAnalyticsLocked(ctx, filter)
	if err != nil {
		return nil, 0, false, err
	}
	limit, offset := normalizeMemPagePagination(page, pageSize)
	search := strings.ToLower(strings.TrimSpace(pf.filter.Search))

	revSessions := make(map[uuid.UUID]bool)
	for _, rev := range m.revenues {
		if rev.WebsiteID != pf.filter.WebsiteID {
			continue
		}
		if rev.CreatedAt.Before(pf.filter.StartAt) || rev.CreatedAt.After(pf.filter.EndAt) {
			continue
		}
		if strings.ToUpper(rev.Currency) == normCur {
			revSessions[rev.SessionID] = true
		}
	}

	type sessAgg struct {
		sess     MemSession
		hostname string
		firstAt  time.Time
		lastAt   time.Time
		visits   map[uuid.UUID]struct{}
		views    int64
		events   int64
	}
	groups := make(map[uuid.UUID]*sessAgg)
	for _, ev := range m.events {
		if !revSessions[ev.SessionID] {
			continue
		}
		sess, ok := m.eventMatchesLocked(pf, ev)
		if !ok || sess.SessionID == uuid.Nil {
			continue
		}
		if search != "" {
			if !strings.Contains(strings.ToLower(sess.DistinctID), search) &&
				!strings.Contains(strings.ToLower(sess.City), search) &&
				!strings.Contains(strings.ToLower(sess.Browser), search) &&
				!strings.Contains(strings.ToLower(sess.OS), search) &&
				!strings.Contains(strings.ToLower(sess.Device), search) {
				continue
			}
		}
		agg, exists := groups[ev.SessionID]
		if !exists {
			agg = &sessAgg{
				sess:     sess,
				hostname: ev.Hostname,
				firstAt:  ev.CreatedAt,
				lastAt:   ev.CreatedAt,
				visits:   make(map[uuid.UUID]struct{}),
			}
			groups[ev.SessionID] = agg
		} else {
			if ev.Hostname > agg.hostname {
				agg.hostname = ev.Hostname
			}
			if ev.CreatedAt.Before(agg.firstAt) {
				agg.firstAt = ev.CreatedAt
			}
			if ev.CreatedAt.After(agg.lastAt) {
				agg.lastAt = ev.CreatedAt
			}
		}
		agg.visits[ev.VisitID] = struct{}{}
		if ev.EventType == 1 {
			agg.views++
		} else if ev.EventType == 2 {
			agg.events++
		}
	}

	rows := make([]domain.WebsiteSessionRow, 0, len(groups))
	for sid, agg := range groups {
		rows = append(rows, domain.WebsiteSessionRow{
			ID:        sid,
			WebsiteID: agg.sess.WebsiteID,
			Hostname:  agg.hostname,
			Browser:   agg.sess.Browser,
			OS:        agg.sess.OS,
			Device:    agg.sess.Device,
			Screen:    agg.sess.Screen,
			Language:  agg.sess.Language,
			Country:   strings.TrimSpace(agg.sess.Country),
			Region:    agg.sess.Region,
			City:      agg.sess.City,
			FirstAt:   agg.firstAt,
			LastAt:    agg.lastAt,
			CreatedAt: agg.lastAt,
			Visits:    int64(len(agg.visits)),
			Views:     agg.views,
			Events:    agg.events,
		})
	}

	total := len(rows)
	isCapped := maxResults > 0 && total > maxResults
	if maxResults > 0 && total > maxResults {
		total = maxResults
	}
	if total == 0 {
		return []domain.WebsiteSessionRow{}, 0, isCapped, nil
	}

	sort.Slice(rows, func(i, j int) bool {
		if !rows[i].LastAt.Equal(rows[j].LastAt) {
			return rows[i].LastAt.After(rows[j].LastAt)
		}
		return rows[i].ID.String() < rows[j].ID.String()
	})
	if offset >= total {
		return []domain.WebsiteSessionRow{}, total, isCapped, nil
	}
	end := min(offset+limit, total)
	return rows[offset:end], total, isCapped, nil
}

func resolveMemPerfMetric(metric string) (string, error) {
	if metric == "" {
		metric = "lcp"
	}
	if !store.IsValidPerformanceMetric(metric) {
		return "", fmt.Errorf("%w: unsupported performance metric %q", domain.ErrValidation, metric)
	}
	return metric, nil
}

func memPerfVitalValue(metric string, ev store.EventEnvelope) *float64 {
	switch metric {
	case "lcp":
		return ev.LCP
	case "inp":
		return ev.INP
	case "cls":
		return ev.CLS
	case "fcp":
		return ev.FCP
	case "ttfb":
		return ev.TTFB
	default:
		return nil
	}
}

func (m *MemStore) perfEventMatchesLocked(pf memPreparedFilter, ev store.EventEnvelope) (MemSession, bool) {
	if ev.WebsiteID != pf.filter.WebsiteID || ev.EventType != 5 {
		return MemSession{}, false
	}
	if ev.CreatedAt.Before(pf.filter.StartAt) || ev.CreatedAt.After(pf.filter.EndAt) {
		return MemSession{}, false
	}
	if pf.cohortSessions != nil && !pf.cohortSessions[ev.SessionID] {
		return MemSession{}, false
	}
	if pf.nonBounceVisits != nil && !pf.nonBounceVisits[memVisitKey{sessionID: ev.SessionID, visitID: ev.VisitID}] {
		return MemSession{}, false
	}
	sess, hasSess := m.analyticsSessions[ev.SessionID]
	if hasSess && sess.WebsiteID != pf.filter.WebsiteID {
		hasSess = false
		sess = MemSession{}
	}
	if !matchCompiledPredicates(pf.preds, pf.filter.Match, ev, sess, hasSess) {
		return MemSession{}, false
	}
	if !m.matchEventPropertiesLocked(ev, pf.props, pf.loc) {
		return MemSession{}, false
	}
	return sess, true
}

func computeMemVitalPercentiles(vals []float64) domain.VitalPercentiles {
	if len(vals) == 0 {
		return domain.VitalPercentiles{}
	}
	sorted := slices.Clone(vals)
	sort.Float64s(sorted)
	return domain.VitalPercentiles{
		P50: memPercentileCont(sorted, 0.5),
		P75: memPercentileCont(sorted, 0.75),
		P95: memPercentileCont(sorted, 0.95),
	}
}

func (m *MemStore) GetPerformanceStats(ctx context.Context, metric string, filter store.AnalyticsFilter) (domain.PerformanceStats, error) {
	normMetric, err := resolveMemPerfMetric(metric)
	if err != nil {
		return domain.PerformanceStats{}, err
	}

	m.mu.RLock()
	defer m.mu.RUnlock()

	pf, err := m.prepareAnalyticsLocked(ctx, filter)
	if err != nil {
		return domain.PerformanceStats{}, err
	}

	var lcpVals, inpVals, clsVals, fcpVals, ttfbVals []float64
	var count int64
	for _, ev := range m.events {
		if _, ok := m.perfEventMatchesLocked(pf, ev); !ok {
			continue
		}
		if ev.LCP != nil {
			lcpVals = append(lcpVals, *ev.LCP)
		}
		if ev.INP != nil {
			inpVals = append(inpVals, *ev.INP)
		}
		if ev.CLS != nil {
			clsVals = append(clsVals, *ev.CLS)
		}
		if ev.FCP != nil {
			fcpVals = append(fcpVals, *ev.FCP)
		}
		if ev.TTFB != nil {
			ttfbVals = append(ttfbVals, *ev.TTFB)
		}
		if memPerfVitalValue(normMetric, ev) != nil {
			count++
		}
	}

	return domain.PerformanceStats{
		LCP:   computeMemVitalPercentiles(lcpVals),
		INP:   computeMemVitalPercentiles(inpVals),
		CLS:   computeMemVitalPercentiles(clsVals),
		FCP:   computeMemVitalPercentiles(fcpVals),
		TTFB:  computeMemVitalPercentiles(ttfbVals),
		Count: count,
	}, nil
}

func (m *MemStore) GetPerformanceChart(ctx context.Context, metric string, filter store.AnalyticsFilter) ([]domain.PerformanceChartPoint, error) {
	normMetric, err := resolveMemPerfMetric(metric)
	if err != nil {
		return nil, err
	}

	m.mu.RLock()
	defer m.mu.RUnlock()

	pf, err := m.prepareAnalyticsLocked(ctx, filter)
	if err != nil {
		return nil, err
	}
	unit, err := resolveMemSeriesUnit(pf)
	if err != nil {
		return nil, err
	}

	buckets := make(map[string][]float64)
	for _, ev := range m.events {
		if _, ok := m.perfEventMatchesLocked(pf, ev); !ok {
			continue
		}
		t := store.FormatSeriesBucket(ev.CreatedAt, unit, pf.loc)
		if _, exists := buckets[t]; !exists {
			buckets[t] = nil
		}
		if v := memPerfVitalValue(normMetric, ev); v != nil {
			buckets[t] = append(buckets[t], *v)
		}
	}

	out := make([]domain.PerformanceChartPoint, 0, len(buckets))
	for t, vals := range buckets {
		pcts := computeMemVitalPercentiles(vals)
		out = append(out, domain.PerformanceChartPoint{
			T:   t,
			P50: pcts.P50,
			P75: pcts.P75,
			P95: pcts.P95,
		})
	}
	sort.Slice(out, func(i, j int) bool {
		return out[i].T < out[j].T
	})
	return out, nil
}

func (m *MemStore) GetPerformanceMetrics(ctx context.Context, metric, metricType string, filter store.AnalyticsFilter) ([]domain.PerformanceMetricRow, error) {
	normMetric, err := resolveMemPerfMetric(metric)
	if err != nil {
		return nil, err
	}
	if !store.IsValidPerformanceMetricType(metricType) {
		return nil, fmt.Errorf("%w: unsupported performance metric type %q", domain.ErrValidation, metricType)
	}

	m.mu.RLock()
	defer m.mu.RUnlock()

	pf, err := m.prepareAnalyticsLocked(ctx, filter)
	if err != nil {
		return nil, err
	}

	needSession := metricType == "device" || metricType == "browser"
	grouped := make(map[string][]float64)
	for _, ev := range m.events {
		sess, ok := m.perfEventMatchesLocked(pf, ev)
		if !ok {
			continue
		}
		if needSession && sess.SessionID == uuid.Nil {
			continue
		}
		var name string
		switch metricType {
		case "path":
			name = ev.URLPath
		case "title":
			name = ev.PageTitle
		case "device":
			name = sess.Device
		case "browser":
			name = sess.Browser
		}
		if _, exists := grouped[name]; !exists {
			grouped[name] = nil
		}
		if v := memPerfVitalValue(normMetric, ev); v != nil {
			grouped[name] = append(grouped[name], *v)
		}
	}

	out := make([]domain.PerformanceMetricRow, 0, len(grouped))
	for name, vals := range grouped {
		pcts := computeMemVitalPercentiles(vals)
		out = append(out, domain.PerformanceMetricRow{
			Name:  name,
			P50:   pcts.P50,
			P75:   pcts.P75,
			P95:   pcts.P95,
			Count: int64(len(vals)),
		})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].P75 != out[j].P75 {
			return out[i].P75 > out[j].P75
		}
		return out[i].Name < out[j].Name
	})

	limit := 500
	if metricType == "device" {
		limit = 0
	}
	if pf.filter.Limit > 0 {
		limit = pf.filter.Limit
		if limit > 10000 {
			limit = 10000
		}
	}
	if limit > 0 && len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}

// --- Phase 6: Links, Pixels, Boards & Shares ---

func cloneUUIDPtr(p *uuid.UUID) *uuid.UUID {
	if p == nil {
		return nil
	}
	v := *p
	return &v
}

func cloneBoolPtr(p *bool) *bool {
	if p == nil {
		return nil
	}
	v := *p
	return &v
}

func cloneAnySlice(s []any) []any {
	if s == nil {
		return nil
	}
	out := make([]any, len(s))
	for i, v := range s {
		switch tv := v.(type) {
		case map[string]any:
			out[i] = cloneAnyMap(tv)
		case []any:
			out[i] = cloneAnySlice(tv)
		default:
			out[i] = v
		}
	}
	return out
}

func cloneAnyMap(m map[string]any) map[string]any {
	if m == nil {
		return nil
	}
	out := make(map[string]any, len(m))
	for k, v := range m {
		switch tv := v.(type) {
		case map[string]any:
			out[k] = cloneAnyMap(tv)
		case []any:
			out[k] = cloneAnySlice(tv)
		default:
			out[k] = v
		}
	}
	return out
}

func cloneLink(l domain.Link) domain.Link {
	l.UserID = cloneUUIDPtr(l.UserID)
	l.TeamID = cloneUUIDPtr(l.TeamID)
	return l
}

func clonePixel(p domain.Pixel) domain.Pixel {
	p.UserID = cloneUUIDPtr(p.UserID)
	p.TeamID = cloneUUIDPtr(p.TeamID)
	return p
}

func cloneBoardParameters(p domain.BoardParameters) domain.BoardParameters {
	p.WebsiteID = cloneUUIDPtr(p.WebsiteID)
	p.PixelID = cloneUUIDPtr(p.PixelID)
	p.LinkID = cloneUUIDPtr(p.LinkID)
	if p.Rows == nil {
		p.Rows = []domain.BoardRow{}
		return p
	}
	rows := make([]domain.BoardRow, len(p.Rows))
	for i, r := range p.Rows {
		rowCopy := domain.BoardRow{ID: r.ID}
		if r.Columns == nil {
			rowCopy.Columns = []domain.BoardColumn{}
		} else {
			cols := make([]domain.BoardColumn, len(r.Columns))
			for j, c := range r.Columns {
				colCopy := domain.BoardColumn{ID: c.ID, Size: c.Size}
				if c.Component != nil {
					comp := *c.Component
					comp.EntityID = cloneUUIDPtr(c.Component.EntityID)
					comp.WebsiteID = cloneUUIDPtr(c.Component.WebsiteID)
					comp.Props = cloneAnyMap(c.Component.Props)
					colCopy.Component = &comp
				}
				cols[j] = colCopy
			}
			rowCopy.Columns = cols
		}
		rows[i] = rowCopy
	}
	p.Rows = rows
	return p
}

func cloneBoard(b domain.Board) domain.Board {
	b.UserID = cloneUUIDPtr(b.UserID)
	b.TeamID = cloneUUIDPtr(b.TeamID)
	b.Parameters = cloneBoardParameters(b.Parameters)
	return b
}

func cloneShare(sh domain.Share) domain.Share {
	sh.WebsiteID = cloneUUIDPtr(sh.WebsiteID)
	sh.LinkID = cloneUUIDPtr(sh.LinkID)
	sh.PixelID = cloneUUIDPtr(sh.PixelID)
	sh.BoardID = cloneUUIDPtr(sh.BoardID)
	sh.CreatedBy = cloneUUIDPtr(sh.CreatedBy)
	sh.Parameters.AllowFilter = cloneBoolPtr(sh.Parameters.AllowFilter)
	if sh.Parameters.Sections != nil {
		secs := make(map[string]bool, len(sh.Parameters.Sections))
		for k, v := range sh.Parameters.Sections {
			secs[k] = v
		}
		sh.Parameters.Sections = secs
	}
	return sh
}

func (m *MemStore) resolveMemWorkspaceAccessLocked(
	userID uuid.UUID,
	isAdmin bool,
	ownerUserID, ownerTeamID *uuid.UUID,
) (workspaceType, teamName, effectiveRole string, canWrite, canManage, ok bool) {
	if ownerTeamID != nil {
		var mem domain.TeamMember
		var isMember bool
		if members := m.teamMembers[*ownerTeamID]; members != nil {
			mem, isMember = members[userID]
		}
		if !isAdmin && !isMember {
			return "", "", "", false, false, false
		}
		workspaceType = "team"
		if t, exists := m.teams[*ownerTeamID]; exists {
			teamName = t.Name
		}
		if isMember {
			effectiveRole = string(mem.Role)
			canManage = isAdmin || mem.Role == domain.TeamRoleOwner || mem.Role == domain.TeamRoleManager
			canWrite = canManage || mem.Role == domain.TeamRoleMember
		} else {
			effectiveRole = string(domain.RoleAdmin)
			canManage = true
			canWrite = true
		}
		return workspaceType, teamName, effectiveRole, canWrite, canManage, true
	}

	isOwner := ownerUserID != nil && *ownerUserID == userID
	if !isAdmin && !isOwner {
		return "", "", "", false, false, false
	}
	workspaceType = "personal"
	if isOwner {
		effectiveRole = "owner"
	} else {
		effectiveRole = string(domain.RoleAdmin)
	}
	return workspaceType, "", effectiveRole, true, true, true
}

func (m *MemStore) deleteSharesByEntityLocked(entityType domain.ShareEntityType, entityID uuid.UUID) {
	for id, sh := range m.shares {
		switch entityType {
		case domain.ShareEntityWebsite:
			if sh.WebsiteID != nil && *sh.WebsiteID == entityID {
				delete(m.shares, id)
			}
		case domain.ShareEntityLink:
			if sh.LinkID != nil && *sh.LinkID == entityID {
				delete(m.shares, id)
			}
		case domain.ShareEntityPixel:
			if sh.PixelID != nil && *sh.PixelID == entityID {
				delete(m.shares, id)
			}
		case domain.ShareEntityBoard:
			if sh.BoardID != nil && *sh.BoardID == entityID {
				delete(m.shares, id)
			}
		}
	}
}

func (m *MemStore) ownerExistsLocked(userID, teamID *uuid.UUID) bool {
	if userID != nil {
		_, ok := m.users[*userID]
		return ok
	}
	if teamID != nil {
		_, ok := m.teams[*teamID]
		return ok
	}
	return false
}

func (m *MemStore) isPublicOwnerActiveLocked(userID, teamID *uuid.UUID) bool {
	if userID != nil {
		u, ok := m.users[*userID]
		return ok && u.IsActive
	}
	if teamID != nil {
		_, ok := m.teams[*teamID]
		return ok
	}
	return false
}

func (m *MemStore) deleteLinkLocked(id uuid.UUID) {
	delete(m.links, id)
	kept := m.linkEvents[:0]
	for _, ev := range m.linkEvents {
		if ev.EntityID != id {
			kept = append(kept, ev)
		}
	}
	m.linkEvents = kept
	m.deleteSharesByEntityLocked(domain.ShareEntityLink, id)
}

func (m *MemStore) deletePixelLocked(id uuid.UUID) {
	delete(m.pixels, id)
	kept := m.pixelEvents[:0]
	for _, ev := range m.pixelEvents {
		if ev.EntityID != id {
			kept = append(kept, ev)
		}
	}
	m.pixelEvents = kept
	m.deleteSharesByEntityLocked(domain.ShareEntityPixel, id)
}

func (m *MemStore) deleteBoardLocked(id uuid.UUID) {
	delete(m.boards, id)
	m.deleteSharesByEntityLocked(domain.ShareEntityBoard, id)
}

// --- Links CRUD ---

func (m *MemStore) ListAccessibleLinks(_ context.Context, userID uuid.UUID, isAdmin bool) ([]domain.AccessibleLink, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	out := []domain.AccessibleLink{}
	for _, l := range m.links {
		wsType, teamName, effRole, canWrite, canManage, ok := m.resolveMemWorkspaceAccessLocked(userID, isAdmin, l.UserID, l.TeamID)
		if !ok {
			continue
		}
		out = append(out, domain.AccessibleLink{
			Link:          cloneLink(l),
			WorkspaceType: wsType,
			TeamName:      teamName,
			EffectiveRole: effRole,
			CanWrite:      canWrite,
			CanManage:     canManage,
		})
	}
	sort.Slice(out, func(i, j int) bool {
		iTeam := out[i].TeamID != nil
		jTeam := out[j].TeamID != nil
		if iTeam != jTeam {
			return !iTeam
		}
		if out[i].Name != out[j].Name {
			return out[i].Name < out[j].Name
		}
		return out[i].ID.String() < out[j].ID.String()
	})
	return out, nil
}

func (m *MemStore) ListTeamLinks(_ context.Context, teamID uuid.UUID) ([]domain.Link, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	out := []domain.Link{}
	for _, l := range m.links {
		if l.TeamID != nil && *l.TeamID == teamID {
			out = append(out, cloneLink(l))
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Name != out[j].Name {
			return out[i].Name < out[j].Name
		}
		return out[i].ID.String() < out[j].ID.String()
	})
	return out, nil
}

func (m *MemStore) GetLinkByID(_ context.Context, id uuid.UUID) (domain.Link, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	l, ok := m.links[id]
	if !ok {
		return domain.Link{}, domain.ErrNotFound
	}
	return cloneLink(l), nil
}

func (m *MemStore) GetLinkBySlug(_ context.Context, slug string) (domain.Link, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	trimmed := strings.TrimSpace(slug)
	for _, l := range m.links {
		if l.Slug == trimmed {
			return cloneLink(l), nil
		}
	}
	return domain.Link{}, domain.ErrNotFound
}

func (m *MemStore) GetLinkBySlugPublic(_ context.Context, slug string) (domain.Link, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	trimmed := strings.TrimSpace(slug)
	for _, l := range m.links {
		if l.Slug == trimmed && m.isPublicOwnerActiveLocked(l.UserID, l.TeamID) {
			return cloneLink(l), nil
		}
	}
	return domain.Link{}, domain.ErrNotFound
}

func (m *MemStore) CreateLink(_ context.Context, link domain.Link) (domain.Link, error) {
	link.Name = strings.TrimSpace(link.Name)
	link.URL = strings.TrimSpace(link.URL)
	link.Slug = strings.TrimSpace(link.Slug)
	if link.Name == "" || link.URL == "" || link.Slug == "" {
		return domain.Link{}, fmt.Errorf("%w: link name, url, and slug are required", domain.ErrValidation)
	}
	if (link.UserID != nil) == (link.TeamID != nil) {
		return domain.Link{}, fmt.Errorf("%w: exactly one of userId or teamId must be set", domain.ErrValidation)
	}
	if link.ID == uuid.Nil {
		link.ID = uuid.New()
	}
	now := time.Now().UTC()
	if link.CreatedAt.IsZero() {
		link.CreatedAt = now
	}
	if link.UpdatedAt.IsZero() {
		link.UpdatedAt = link.CreatedAt
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	if !m.ownerExistsLocked(link.UserID, link.TeamID) {
		return domain.Link{}, fmt.Errorf("%w: owner does not exist", domain.ErrValidation)
	}
	if _, exists := m.links[link.ID]; exists {
		return domain.Link{}, domain.ErrConflict
	}
	for _, existing := range m.links {
		if existing.Slug == link.Slug {
			return domain.Link{}, domain.ErrConflict
		}
	}
	stored := cloneLink(link)
	m.links[stored.ID] = stored
	return cloneLink(stored), nil
}

func (m *MemStore) UpdateLink(_ context.Context, link domain.Link) (domain.Link, error) {
	link.Name = strings.TrimSpace(link.Name)
	link.URL = strings.TrimSpace(link.URL)
	link.Slug = strings.TrimSpace(link.Slug)
	if link.Name == "" || link.URL == "" || link.Slug == "" {
		return domain.Link{}, fmt.Errorf("%w: link name, url, and slug are required", domain.ErrValidation)
	}
	if link.UpdatedAt.IsZero() {
		link.UpdatedAt = time.Now().UTC()
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	existing, ok := m.links[link.ID]
	if !ok {
		return domain.Link{}, domain.ErrNotFound
	}
	for id, other := range m.links {
		if id != link.ID && other.Slug == link.Slug {
			return domain.Link{}, domain.ErrConflict
		}
	}
	existing.Name = link.Name
	existing.URL = link.URL
	existing.Slug = link.Slug
	existing.UpdatedAt = link.UpdatedAt
	m.links[link.ID] = existing
	return cloneLink(existing), nil
}

func (m *MemStore) DeleteLink(_ context.Context, id uuid.UUID) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	if _, ok := m.links[id]; !ok {
		return domain.ErrNotFound
	}
	m.deleteLinkLocked(id)
	return nil
}

// --- Pixels CRUD ---

func (m *MemStore) ListAccessiblePixels(_ context.Context, userID uuid.UUID, isAdmin bool) ([]domain.AccessiblePixel, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	out := []domain.AccessiblePixel{}
	for _, px := range m.pixels {
		wsType, teamName, effRole, canWrite, canManage, ok := m.resolveMemWorkspaceAccessLocked(userID, isAdmin, px.UserID, px.TeamID)
		if !ok {
			continue
		}
		out = append(out, domain.AccessiblePixel{
			Pixel:         clonePixel(px),
			WorkspaceType: wsType,
			TeamName:      teamName,
			EffectiveRole: effRole,
			CanWrite:      canWrite,
			CanManage:     canManage,
		})
	}
	sort.Slice(out, func(i, j int) bool {
		iTeam := out[i].TeamID != nil
		jTeam := out[j].TeamID != nil
		if iTeam != jTeam {
			return !iTeam
		}
		if out[i].Name != out[j].Name {
			return out[i].Name < out[j].Name
		}
		return out[i].ID.String() < out[j].ID.String()
	})
	return out, nil
}

func (m *MemStore) ListTeamPixels(_ context.Context, teamID uuid.UUID) ([]domain.Pixel, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	out := []domain.Pixel{}
	for _, px := range m.pixels {
		if px.TeamID != nil && *px.TeamID == teamID {
			out = append(out, clonePixel(px))
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Name != out[j].Name {
			return out[i].Name < out[j].Name
		}
		return out[i].ID.String() < out[j].ID.String()
	})
	return out, nil
}

func (m *MemStore) GetPixelByID(_ context.Context, id uuid.UUID) (domain.Pixel, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	px, ok := m.pixels[id]
	if !ok {
		return domain.Pixel{}, domain.ErrNotFound
	}
	return clonePixel(px), nil
}

func (m *MemStore) GetPixelBySlug(_ context.Context, slug string) (domain.Pixel, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	trimmed := strings.TrimSpace(slug)
	for _, px := range m.pixels {
		if px.Slug == trimmed {
			return clonePixel(px), nil
		}
	}
	return domain.Pixel{}, domain.ErrNotFound
}

func (m *MemStore) GetPixelBySlugPublic(_ context.Context, slug string) (domain.Pixel, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	trimmed := strings.TrimSpace(slug)
	for _, px := range m.pixels {
		if px.Slug == trimmed && m.isPublicOwnerActiveLocked(px.UserID, px.TeamID) {
			return clonePixel(px), nil
		}
	}
	return domain.Pixel{}, domain.ErrNotFound
}

func (m *MemStore) CreatePixel(_ context.Context, pixel domain.Pixel) (domain.Pixel, error) {
	pixel.Name = strings.TrimSpace(pixel.Name)
	pixel.Slug = strings.TrimSpace(pixel.Slug)
	if pixel.Name == "" || pixel.Slug == "" {
		return domain.Pixel{}, fmt.Errorf("%w: pixel name and slug are required", domain.ErrValidation)
	}
	if (pixel.UserID != nil) == (pixel.TeamID != nil) {
		return domain.Pixel{}, fmt.Errorf("%w: exactly one of userId or teamId must be set", domain.ErrValidation)
	}
	if pixel.ID == uuid.Nil {
		pixel.ID = uuid.New()
	}
	now := time.Now().UTC()
	if pixel.CreatedAt.IsZero() {
		pixel.CreatedAt = now
	}
	if pixel.UpdatedAt.IsZero() {
		pixel.UpdatedAt = pixel.CreatedAt
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	if !m.ownerExistsLocked(pixel.UserID, pixel.TeamID) {
		return domain.Pixel{}, fmt.Errorf("%w: owner does not exist", domain.ErrValidation)
	}
	if _, exists := m.pixels[pixel.ID]; exists {
		return domain.Pixel{}, domain.ErrConflict
	}
	for _, existing := range m.pixels {
		if existing.Slug == pixel.Slug {
			return domain.Pixel{}, domain.ErrConflict
		}
	}
	stored := clonePixel(pixel)
	m.pixels[stored.ID] = stored
	return clonePixel(stored), nil
}

func (m *MemStore) UpdatePixel(_ context.Context, pixel domain.Pixel) (domain.Pixel, error) {
	pixel.Name = strings.TrimSpace(pixel.Name)
	pixel.Slug = strings.TrimSpace(pixel.Slug)
	if pixel.Name == "" || pixel.Slug == "" {
		return domain.Pixel{}, fmt.Errorf("%w: pixel name and slug are required", domain.ErrValidation)
	}
	if pixel.UpdatedAt.IsZero() {
		pixel.UpdatedAt = time.Now().UTC()
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	existing, ok := m.pixels[pixel.ID]
	if !ok {
		return domain.Pixel{}, domain.ErrNotFound
	}
	for id, other := range m.pixels {
		if id != pixel.ID && other.Slug == pixel.Slug {
			return domain.Pixel{}, domain.ErrConflict
		}
	}
	existing.Name = pixel.Name
	existing.Slug = pixel.Slug
	existing.UpdatedAt = pixel.UpdatedAt
	m.pixels[pixel.ID] = existing
	return clonePixel(existing), nil
}

func (m *MemStore) DeletePixel(_ context.Context, id uuid.UUID) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	if _, ok := m.pixels[id]; !ok {
		return domain.ErrNotFound
	}
	m.deletePixelLocked(id)
	return nil
}

// --- Link & Pixel Event Ingestion + Analytics ---

func (m *MemStore) RecordLinkEvent(_ context.Context, hit domain.EntityHitEnvelope) error {
	return m.recordMemEntityEvent(store.EntityEventLink, hit)
}

func (m *MemStore) RecordPixelEvent(_ context.Context, hit domain.EntityHitEnvelope) error {
	return m.recordMemEntityEvent(store.EntityEventPixel, hit)
}

func (m *MemStore) recordMemEntityEvent(kind store.EntityEventKind, hit domain.EntityHitEnvelope) error {
	if kind != store.EntityEventLink && kind != store.EntityEventPixel {
		return fmt.Errorf("%w: unsupported entity event kind %q", domain.ErrValidation, kind)
	}
	if hit.EntityID == uuid.Nil {
		return fmt.Errorf("%w: entityId is required", domain.ErrValidation)
	}
	hit = domain.NormalizeEntityHit(hit, time.Now().UTC())

	m.mu.Lock()
	defer m.mu.Unlock()

	if kind == store.EntityEventLink {
		if _, ok := m.links[hit.EntityID]; !ok {
			return fmt.Errorf("%w: target link does not exist", domain.ErrValidation)
		}
		for _, existing := range m.linkEvents {
			if existing.EventID == hit.EventID {
				return nil
			}
		}
		m.linkEvents = append(m.linkEvents, hit)
	} else {
		if _, ok := m.pixels[hit.EntityID]; !ok {
			return fmt.Errorf("%w: target pixel does not exist", domain.ErrValidation)
		}
		for _, existing := range m.pixelEvents {
			if existing.EventID == hit.EventID {
				return nil
			}
		}
		m.pixelEvents = append(m.pixelEvents, hit)
	}
	return nil
}

func (m *MemStore) entityEventsLocked(kind store.EntityEventKind) ([]domain.EntityHitEnvelope, error) {
	switch kind {
	case store.EntityEventLink:
		return m.linkEvents, nil
	case store.EntityEventPixel:
		return m.pixelEvents, nil
	default:
		return nil, fmt.Errorf("%w: unsupported entity event kind %q", domain.ErrValidation, kind)
	}
}

func listMem12HourBuckets(start, end time.Time, loc *time.Location) []string {
	if start.IsZero() || end.IsZero() || end.Before(start) {
		return []string{}
	}
	if loc == nil {
		loc = time.UTC
	}
	startZ := start.In(loc)
	endZ := end.In(loc)

	curDay := time.Date(startZ.Year(), startZ.Month(), startZ.Day(), 0, 0, 0, 0, loc)
	curHalf := 0
	if startZ.Hour() >= 12 {
		curHalf = 12
	}
	endDay := time.Date(endZ.Year(), endZ.Month(), endZ.Day(), 0, 0, 0, 0, loc)
	endHalf := 0
	if endZ.Hour() >= 12 {
		endHalf = 12
	}

	const maxBuckets = 50000
	buckets := make([]string, 0, 16)
	for i := 0; i < maxBuckets; i++ {
		if curDay.After(endDay) || (curDay.Equal(endDay) && curHalf > endHalf) {
			break
		}
		key := time.Date(curDay.Year(), curDay.Month(), curDay.Day(), curHalf, 0, 0, 0, time.UTC).Format("2006-01-02T15:04:05Z")
		buckets = append(buckets, key)
		if curHalf == 0 {
			curHalf = 12
		} else {
			curHalf = 0
			curDay = curDay.AddDate(0, 0, 1)
		}
	}
	return buckets
}

func (m *MemStore) GetEntityListCharts(
	_ context.Context,
	kind store.EntityEventKind,
	ids []uuid.UUID,
	startAt, endAt time.Time,
	tz string,
) (map[uuid.UUID]domain.EntityListChart, error) {
	normTZ, loc, err := memValidateTimezone(tz)
	if err != nil {
		return nil, err
	}
	if len(ids) == 0 {
		return map[uuid.UUID]domain.EntityListChart{}, nil
	}
	if endAt.IsZero() {
		endAt = time.Now().UTC()
	}
	if startAt.IsZero() {
		startAt = endAt.Add(-7 * 24 * time.Hour)
	}
	_ = normTZ

	buckets := listMem12HourBuckets(startAt, endAt, loc)
	bucketIndex := make(map[string]int, len(buckets))
	for i, b := range buckets {
		bucketIndex[b] = i
	}

	out := make(map[uuid.UUID]domain.EntityListChart, len(ids))
	idSet := make(map[uuid.UUID]struct{}, len(ids))
	for _, id := range ids {
		idSet[id] = struct{}{}
		out[id] = domain.EntityListChart{
			Values: make([]int64, len(buckets)),
		}
	}

	if endAt.Before(startAt) || len(buckets) == 0 {
		return out, nil
	}

	m.mu.RLock()
	defer m.mu.RUnlock()

	events, err := m.entityEventsLocked(kind)
	if err != nil {
		return nil, err
	}

	for _, ev := range events {
		if _, ok := idSet[ev.EntityID]; !ok {
			continue
		}
		if ev.CreatedAt.Before(startAt) || ev.CreatedAt.After(endAt) {
			continue
		}
		z := ev.CreatedAt.In(loc)
		half := 0
		if z.Hour() >= 12 {
			half = 12
		}
		bucketKey := time.Date(z.Year(), z.Month(), z.Day(), half, 0, 0, 0, time.UTC).Format("2006-01-02T15:04:05Z")
		chart := out[ev.EntityID]
		if idx, ok := bucketIndex[bucketKey]; ok {
			chart.Values[idx]++
		}
		chart.Total++
		out[ev.EntityID] = chart
	}
	return out, nil
}

func (m *MemStore) GetEntityStats(
	_ context.Context,
	kind store.EntityEventKind,
	entityID uuid.UUID,
	startAt, endAt time.Time,
) (domain.StatsSummary, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	events, err := m.entityEventsLocked(kind)
	if err != nil {
		return domain.StatsSummary{}, err
	}

	type visitAgg struct {
		c       int64
		minTime time.Time
		maxTime time.Time
	}
	visits := make(map[memVisitKey]*visitAgg)
	for _, ev := range events {
		if ev.EntityID != entityID || ev.CreatedAt.Before(startAt) || ev.CreatedAt.After(endAt) {
			continue
		}
		vk := memVisitKey{sessionID: ev.SessionID, visitID: ev.VisitID}
		agg, exists := visits[vk]
		if !exists {
			visits[vk] = &visitAgg{c: 1, minTime: ev.CreatedAt, maxTime: ev.CreatedAt}
			continue
		}
		agg.c++
		if ev.CreatedAt.Before(agg.minTime) {
			agg.minTime = ev.CreatedAt
		}
		if ev.CreatedAt.After(agg.maxTime) {
			agg.maxTime = ev.CreatedAt
		}
	}

	var out domain.StatsSummary
	uniqueSessions := make(map[uuid.UUID]struct{})
	uniqueVisits := make(map[uuid.UUID]struct{})
	for vk, agg := range visits {
		out.Pageviews += agg.c
		uniqueSessions[vk.sessionID] = struct{}{}
		uniqueVisits[vk.visitID] = struct{}{}
		if agg.c == 1 {
			out.Bounces++
		}
		out.TotalTime += int64(math.Floor(agg.maxTime.Sub(agg.minTime).Seconds()))
	}
	out.Visitors = int64(len(uniqueSessions))
	out.Visits = int64(len(uniqueVisits))
	return out, nil
}

func (m *MemStore) GetEntityPageviewsSeries(
	_ context.Context,
	kind store.EntityEventKind,
	entityID uuid.UUID,
	startAt, endAt time.Time,
	tz, unit string,
) (domain.PageviewsSeries, error) {
	if unit == "" {
		unit = store.UnitDay
	}
	normTZ, loc, err := memValidateTimezone(tz)
	if err != nil {
		return domain.PageviewsSeries{}, err
	}
	if _, err := formatMemSeriesBucket(time.Now().UTC(), loc, unit); err != nil {
		return domain.PageviewsSeries{}, err
	}

	m.mu.RLock()
	defer m.mu.RUnlock()

	events, err := m.entityEventsLocked(kind)
	if err != nil {
		return domain.PageviewsSeries{}, err
	}

	pvBuckets := make(map[string]int64)
	sessBuckets := make(map[string]map[uuid.UUID]struct{})
	for _, ev := range events {
		if ev.EntityID != entityID || ev.CreatedAt.Before(startAt) || ev.CreatedAt.After(endAt) {
			continue
		}
		key := store.FormatSeriesBucket(ev.CreatedAt, unit, loc)
		pvBuckets[key]++
		if sessBuckets[key] == nil {
			sessBuckets[key] = make(map[uuid.UUID]struct{})
		}
		sessBuckets[key][ev.SessionID] = struct{}{}
	}

	keys := make([]string, 0, len(pvBuckets))
	for k := range pvBuckets {
		keys = append(keys, k)
	}
	sort.Strings(keys)

	pvs := make([]domain.SeriesPoint, 0, len(keys))
	sess := make([]domain.SeriesPoint, 0, len(keys))
	for _, k := range keys {
		pvs = append(pvs, domain.SeriesPoint{X: k, Y: pvBuckets[k]})
		sess = append(sess, domain.SeriesPoint{X: k, Y: int64(len(sessBuckets[k]))})
	}

	return domain.PageviewsSeries{
		Pageviews: store.ZeroFillSeries(startAt, endAt, unit, normTZ, pvs),
		Sessions:  store.ZeroFillSeries(startAt, endAt, unit, normTZ, sess),
		StartDate: startAt,
		EndDate:   endAt,
	}, nil
}

func memEntityMetricField(metricType string, ev domain.EntityHitEnvelope) (string, bool) {
	switch metricType {
	case "path":
		return ev.URLPath, true
	case "fullPath":
		if ev.URLPath == "" {
			return "", true
		}
		if ev.URLQuery != "" {
			return ev.URLPath + "?" + ev.URLQuery, true
		}
		return ev.URLPath, true
	case "query":
		return ev.URLQuery, true
	case "hostname":
		return ev.Hostname, true
	case "utmSource":
		return ev.UTMSource, true
	case "utmMedium":
		return ev.UTMMedium, true
	case "utmCampaign":
		return ev.UTMCampaign, true
	case "utmContent":
		return ev.UTMContent, true
	case "utmTerm":
		return ev.UTMTerm, true
	case "browser":
		return ev.Browser, true
	case "os":
		return ev.OS, true
	case "device":
		return ev.Device, true
	case "screen":
		return ev.Screen, true
	case "language":
		return memLeft2Lower(ev.Language), true
	case "country":
		return strings.TrimSpace(ev.Country), true
	case "region":
		return ev.Region, true
	case "city":
		return ev.City, true
	default:
		return "", false
	}
}

func (m *MemStore) GetEntityMetrics(
	_ context.Context,
	kind store.EntityEventKind,
	entityID uuid.UUID,
	metricType string,
	startAt, endAt time.Time,
	limit, offset int,
) ([]domain.MetricRow, error) {
	limit, offset = normalizeMemMetricLimitOffset(limit, offset)

	m.mu.RLock()
	defer m.mu.RUnlock()

	events, err := m.entityEventsLocked(kind)
	if err != nil {
		return nil, err
	}

	if metricType == "channel" {
		type rankedEvent struct {
			raw       string
			createdAt time.Time
			eventID   uuid.UUID
		}
		bestByVisit := make(map[memVisitKey]rankedEvent)
		for _, ev := range events {
			if ev.EntityID != entityID || ev.CreatedAt.Before(startAt) || ev.CreatedAt.After(endAt) {
				continue
			}
			raw := classifyChannelRaw(ev.ReferrerDomain, ev.URLQuery, ev.UTMMedium, ev.UTMSource, ev.Hostname)
			vk := memVisitKey{sessionID: ev.SessionID, visitID: ev.VisitID}
			cand := rankedEvent{raw: raw, createdAt: ev.CreatedAt, eventID: ev.EventID}
			cur, exists := bestByVisit[vk]
			if !exists {
				bestByVisit[vk] = cand
				continue
			}
			candRank, curRank := 1, 1
			if cand.raw != "" {
				candRank = 0
			}
			if cur.raw != "" {
				curRank = 0
			}
			if candRank < curRank ||
				(candRank == curRank && (cand.createdAt.Before(cur.createdAt) ||
					(cand.createdAt.Equal(cur.createdAt) && cand.eventID.String() < cur.eventID.String()))) {
				bestByVisit[vk] = cand
			}
		}

		sessionsByChan := make(map[string]map[uuid.UUID]struct{})
		for vk, chosen := range bestByVisit {
			ch := chosen.raw
			if ch == "" {
				ch = "direct"
			}
			if sessionsByChan[ch] == nil {
				sessionsByChan[ch] = make(map[uuid.UUID]struct{})
			}
			sessionsByChan[ch][vk.sessionID] = struct{}{}
		}
		rows := make([]domain.MetricRow, 0, len(sessionsByChan))
		for ch, sess := range sessionsByChan {
			rows = append(rows, domain.MetricRow{X: ch, Y: int64(len(sess))})
		}
		return sortAndPaginateMetricRows(rows, limit, offset), nil
	}

	var entryExit map[uuid.UUID]domain.EntityHitEnvelope
	if metricType == "entry" || metricType == "exit" {
		entryExit = make(map[uuid.UUID]domain.EntityHitEnvelope)
		isExit := metricType == "exit"
		for _, ev := range events {
			if ev.EntityID != entityID || ev.CreatedAt.Before(startAt) || ev.CreatedAt.After(endAt) {
				continue
			}
			cur, ok := entryExit[ev.VisitID]
			if !ok || (isExit && ev.CreatedAt.After(cur.CreatedAt)) || (!isExit && ev.CreatedAt.Before(cur.CreatedAt)) {
				entryExit[ev.VisitID] = ev
			}
		}
	}

	includeCountry := metricType == "city" || metricType == "region"
	type groupKey struct {
		x       string
		country string
	}
	grouped := make(map[groupKey]map[uuid.UUID]struct{})
	for _, ev := range events {
		if ev.EntityID != entityID || ev.CreatedAt.Before(startAt) || ev.CreatedAt.After(endAt) {
			continue
		}
		var val string
		switch metricType {
		case "entry", "exit":
			picked, ok := entryExit[ev.VisitID]
			if !ok {
				continue
			}
			val = picked.URLPath
		case "referrer":
			if ev.ReferrerDomain == "" || ev.ReferrerDomain == memStripWWW(ev.Hostname) {
				continue
			}
			val = ev.ReferrerDomain
		case "domain":
			if ev.ReferrerDomain == "" || ev.ReferrerDomain == memStripWWW(ev.Hostname) {
				continue
			}
			val = store.GroupDomain(ev.ReferrerDomain)
		default:
			v, ok := memEntityMetricField(metricType, ev)
			if !ok {
				return nil, fmt.Errorf("%w: unsupported entity metric type %q", domain.ErrValidation, metricType)
			}
			val = v
		}
		if val == "" {
			continue
		}
		gk := groupKey{x: val}
		if includeCountry {
			gk.country = strings.TrimSpace(ev.Country)
		}
		if grouped[gk] == nil {
			grouped[gk] = make(map[uuid.UUID]struct{})
		}
		grouped[gk][ev.SessionID] = struct{}{}
	}

	rows := make([]domain.MetricRow, 0, len(grouped))
	for gk, sessSet := range grouped {
		rows = append(rows, domain.MetricRow{X: gk.x, Y: int64(len(sessSet)), Country: gk.country})
	}
	return sortAndPaginateMetricRows(rows, limit, offset), nil
}

func (m *MemStore) GetEntityDateRange(_ context.Context, kind store.EntityEventKind, entityID uuid.UUID) (domain.DateRange, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	events, err := m.entityEventsLocked(kind)
	if err != nil {
		return domain.DateRange{}, err
	}

	minBound := time.Date(2000, 1, 1, 0, 0, 0, 0, time.UTC)
	var minT, maxT time.Time
	found := false
	for _, ev := range events {
		if ev.EntityID != entityID || ev.CreatedAt.Before(minBound) {
			continue
		}
		if !found {
			minT, maxT = ev.CreatedAt, ev.CreatedAt
			found = true
			continue
		}
		if ev.CreatedAt.Before(minT) {
			minT = ev.CreatedAt
		}
		if ev.CreatedAt.After(maxT) {
			maxT = ev.CreatedAt
		}
	}
	if !found {
		return domain.DateRange{}, nil
	}
	return domain.DateRange{StartDate: &minT, EndDate: &maxT}, nil
}

// --- Boards CRUD ---

func (m *MemStore) ListAccessibleBoards(_ context.Context, userID uuid.UUID, isAdmin bool) ([]domain.AccessibleBoard, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	out := []domain.AccessibleBoard{}
	for _, b := range m.boards {
		wsType, teamName, effRole, canWrite, canManage, ok := m.resolveMemWorkspaceAccessLocked(userID, isAdmin, b.UserID, b.TeamID)
		if !ok {
			continue
		}
		out = append(out, domain.AccessibleBoard{
			Board:         cloneBoard(b),
			WorkspaceType: wsType,
			TeamName:      teamName,
			EffectiveRole: effRole,
			CanWrite:      canWrite,
			CanManage:     canManage,
		})
	}
	sort.Slice(out, func(i, j int) bool {
		iTeam := out[i].TeamID != nil
		jTeam := out[j].TeamID != nil
		if iTeam != jTeam {
			return !iTeam
		}
		if out[i].Name != out[j].Name {
			return out[i].Name < out[j].Name
		}
		return out[i].ID.String() < out[j].ID.String()
	})
	return out, nil
}

func (m *MemStore) ListTeamBoards(_ context.Context, teamID uuid.UUID) ([]domain.Board, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	out := []domain.Board{}
	for _, b := range m.boards {
		if b.TeamID != nil && *b.TeamID == teamID {
			out = append(out, cloneBoard(b))
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Name != out[j].Name {
			return out[i].Name < out[j].Name
		}
		return out[i].ID.String() < out[j].ID.String()
	})
	return out, nil
}

func (m *MemStore) GetBoardByID(_ context.Context, id uuid.UUID) (domain.Board, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	b, ok := m.boards[id]
	if !ok {
		return domain.Board{}, domain.ErrNotFound
	}
	return cloneBoard(b), nil
}

func (m *MemStore) GetDashboardByUserID(_ context.Context, userID uuid.UUID) (domain.Board, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	var found *domain.Board
	for _, b := range m.boards {
		if b.Type == domain.BoardTypeDashboard && b.UserID != nil && *b.UserID == userID {
			if found == nil || b.UpdatedAt.After(found.UpdatedAt) {
				cp := cloneBoard(b)
				found = &cp
			}
		}
	}
	if found == nil {
		return domain.Board{}, domain.ErrNotFound
	}
	return *found, nil
}

func (m *MemStore) CreateBoard(_ context.Context, board domain.Board) (domain.Board, error) {
	board.Name = strings.TrimSpace(board.Name)
	if board.Name == "" {
		return domain.Board{}, fmt.Errorf("%w: board name is required", domain.ErrValidation)
	}
	if board.Type == "" {
		board.Type = domain.BoardTypeMixed
	}
	if !domain.IsValidBoardType(board.Type) {
		return domain.Board{}, fmt.Errorf("%w: invalid board type %q", domain.ErrValidation, board.Type)
	}
	if (board.UserID != nil) == (board.TeamID != nil) {
		return domain.Board{}, fmt.Errorf("%w: exactly one of userId or teamId must be set", domain.ErrValidation)
	}
	if board.ID == uuid.Nil {
		board.ID = uuid.New()
	}
	now := time.Now().UTC()
	if board.CreatedAt.IsZero() {
		board.CreatedAt = now
	}
	if board.UpdatedAt.IsZero() {
		board.UpdatedAt = board.CreatedAt
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	if !m.ownerExistsLocked(board.UserID, board.TeamID) {
		return domain.Board{}, fmt.Errorf("%w: owner does not exist", domain.ErrValidation)
	}
	if _, exists := m.boards[board.ID]; exists {
		return domain.Board{}, domain.ErrConflict
	}
	if board.Type == domain.BoardTypeDashboard && board.UserID != nil {
		for _, existing := range m.boards {
			if existing.Type == domain.BoardTypeDashboard && existing.UserID != nil && *existing.UserID == *board.UserID {
				return domain.Board{}, domain.ErrConflict
			}
		}
	}
	stored := cloneBoard(board)
	m.boards[stored.ID] = stored
	return cloneBoard(stored), nil
}

func (m *MemStore) UpsertDashboard(_ context.Context, userID uuid.UUID, board domain.Board) (domain.Board, error) {
	if userID == uuid.Nil {
		return domain.Board{}, fmt.Errorf("%w: userId is required", domain.ErrValidation)
	}
	board.Name = strings.TrimSpace(board.Name)
	if board.Name == "" {
		board.Name = "Dashboard"
	}
	now := time.Now().UTC()
	if board.UpdatedAt.IsZero() {
		board.UpdatedAt = now
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	for id, existing := range m.boards {
		if existing.Type == domain.BoardTypeDashboard && existing.UserID != nil && *existing.UserID == userID {
			existing.Name = board.Name
			existing.Description = board.Description
			existing.Parameters = cloneBoardParameters(board.Parameters)
			existing.UpdatedAt = board.UpdatedAt
			m.boards[id] = existing
			return cloneBoard(existing), nil
		}
	}

	if board.ID == uuid.Nil {
		board.ID = uuid.New()
	}
	if board.CreatedAt.IsZero() {
		board.CreatedAt = now
	}
	uid := userID
	board.Type = domain.BoardTypeDashboard
	board.UserID = &uid
	board.TeamID = nil
	stored := cloneBoard(board)
	m.boards[stored.ID] = stored
	return cloneBoard(stored), nil
}

func (m *MemStore) UpdateBoard(_ context.Context, board domain.Board) (domain.Board, error) {
	board.Name = strings.TrimSpace(board.Name)
	if board.Name == "" {
		return domain.Board{}, fmt.Errorf("%w: board name is required", domain.ErrValidation)
	}
	if board.Type != "" && !domain.IsValidBoardType(board.Type) {
		return domain.Board{}, fmt.Errorf("%w: invalid board type %q", domain.ErrValidation, board.Type)
	}
	if board.UpdatedAt.IsZero() {
		board.UpdatedAt = time.Now().UTC()
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	existing, ok := m.boards[board.ID]
	if !ok {
		return domain.Board{}, domain.ErrNotFound
	}
	if board.Type != "" {
		existing.Type = board.Type
	}
	existing.Name = board.Name
	existing.Description = board.Description
	existing.Parameters = cloneBoardParameters(board.Parameters)
	existing.UpdatedAt = board.UpdatedAt
	m.boards[board.ID] = existing
	return cloneBoard(existing), nil
}

func (m *MemStore) DeleteBoard(_ context.Context, id uuid.UUID) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	if _, ok := m.boards[id]; !ok {
		return domain.ErrNotFound
	}
	m.deleteBoardLocked(id)
	return nil
}

// --- Shares CRUD ---

func validateMemShareParameters(p domain.ShareParameters) error {
	if p.Theme != "" && p.Theme != "light" && p.Theme != "dark" {
		return fmt.Errorf("%w: invalid share theme %q", domain.ErrValidation, p.Theme)
	}
	if len(p.Sections) > domain.MaxShareSectionsKeys {
		return fmt.Errorf("%w: share sections exceed maximum of %d keys", domain.ErrValidation, domain.MaxShareSectionsKeys)
	}
	for k := range p.Sections {
		if !domain.IsValidWebsiteShareSection(k) {
			return fmt.Errorf("%w: invalid share section %q", domain.ErrValidation, k)
		}
	}
	return nil
}

func resolveMemShareTargets(share *domain.Share) error {
	var setType domain.ShareEntityType
	var setID uuid.UUID
	count := 0

	check := func(t domain.ShareEntityType, ptr *uuid.UUID) {
		if ptr != nil {
			count++
			setType = t
			setID = *ptr
		}
	}
	check(domain.ShareEntityWebsite, share.WebsiteID)
	check(domain.ShareEntityLink, share.LinkID)
	check(domain.ShareEntityPixel, share.PixelID)
	check(domain.ShareEntityBoard, share.BoardID)

	if count > 1 {
		return fmt.Errorf("%w: share must reference exactly one entity", domain.ErrValidation)
	}
	if count == 1 {
		if setID == uuid.Nil {
			return fmt.Errorf("%w: share entity id must not be nil", domain.ErrValidation)
		}
		if share.EntityType != "" && share.EntityType != setType {
			return fmt.Errorf("%w: share entityType %q conflicts with typed FK %q", domain.ErrValidation, share.EntityType, setType)
		}
		if share.EntityID != uuid.Nil && share.EntityID != setID {
			return fmt.Errorf("%w: share entityId conflicts with typed FK", domain.ErrValidation)
		}
		share.EntityType = setType
		share.EntityID = setID
		return nil
	}

	if !share.EntityType.IsValid() || share.EntityID == uuid.Nil {
		return fmt.Errorf("%w: share requires a valid entityType and entityId", domain.ErrValidation)
	}
	idCopy := share.EntityID
	switch share.EntityType {
	case domain.ShareEntityWebsite:
		share.WebsiteID = &idCopy
	case domain.ShareEntityLink:
		share.LinkID = &idCopy
	case domain.ShareEntityPixel:
		share.PixelID = &idCopy
	case domain.ShareEntityBoard:
		share.BoardID = &idCopy
	}
	return nil
}

func shareMatchesEntity(sh domain.Share, entityType domain.ShareEntityType, entityID uuid.UUID) bool {
	switch entityType {
	case domain.ShareEntityWebsite:
		return sh.WebsiteID != nil && *sh.WebsiteID == entityID
	case domain.ShareEntityLink:
		return sh.LinkID != nil && *sh.LinkID == entityID
	case domain.ShareEntityPixel:
		return sh.PixelID != nil && *sh.PixelID == entityID
	case domain.ShareEntityBoard:
		return sh.BoardID != nil && *sh.BoardID == entityID
	default:
		return false
	}
}

func (m *MemStore) ListSharesByEntity(_ context.Context, entityType domain.ShareEntityType, entityID uuid.UUID) ([]domain.Share, error) {
	if !entityType.IsValid() {
		return nil, fmt.Errorf("%w: invalid share entityType %q", domain.ErrValidation, entityType)
	}

	m.mu.RLock()
	defer m.mu.RUnlock()

	out := []domain.Share{}
	for _, sh := range m.shares {
		if shareMatchesEntity(sh, entityType, entityID) {
			out = append(out, cloneShare(sh))
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if !out[i].CreatedAt.Equal(out[j].CreatedAt) {
			return out[i].CreatedAt.After(out[j].CreatedAt)
		}
		if out[i].Name != out[j].Name {
			return out[i].Name < out[j].Name
		}
		return out[i].ID.String() < out[j].ID.String()
	})
	return out, nil
}

func (m *MemStore) GetShareByID(_ context.Context, id uuid.UUID) (domain.Share, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	sh, ok := m.shares[id]
	if !ok {
		return domain.Share{}, domain.ErrNotFound
	}
	return cloneShare(sh), nil
}

func (m *MemStore) GetShareBySlug(_ context.Context, slug string) (domain.Share, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	trimmed := strings.TrimSpace(slug)
	for _, sh := range m.shares {
		if sh.Slug == trimmed {
			return cloneShare(sh), nil
		}
	}
	return domain.Share{}, domain.ErrNotFound
}

func (m *MemStore) CreateShare(_ context.Context, share domain.Share) (domain.Share, error) {
	share.Slug = strings.TrimSpace(share.Slug)
	share.Name = strings.TrimSpace(share.Name)
	if share.Slug == "" || share.Name == "" {
		return domain.Share{}, fmt.Errorf("%w: share slug and name are required", domain.ErrValidation)
	}
	if err := validateMemShareParameters(share.Parameters); err != nil {
		return domain.Share{}, err
	}
	if err := resolveMemShareTargets(&share); err != nil {
		return domain.Share{}, err
	}
	if share.ID == uuid.Nil {
		share.ID = uuid.New()
	}
	now := time.Now().UTC()
	if share.CreatedAt.IsZero() {
		share.CreatedAt = now
	}
	if share.UpdatedAt.IsZero() {
		share.UpdatedAt = share.CreatedAt
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	switch share.EntityType {
	case domain.ShareEntityWebsite:
		if _, ok := m.websites[share.EntityID]; !ok {
			return domain.Share{}, fmt.Errorf("%w: target website does not exist", domain.ErrValidation)
		}
	case domain.ShareEntityLink:
		if _, ok := m.links[share.EntityID]; !ok {
			return domain.Share{}, fmt.Errorf("%w: target link does not exist", domain.ErrValidation)
		}
	case domain.ShareEntityPixel:
		if _, ok := m.pixels[share.EntityID]; !ok {
			return domain.Share{}, fmt.Errorf("%w: target pixel does not exist", domain.ErrValidation)
		}
	case domain.ShareEntityBoard:
		if _, ok := m.boards[share.EntityID]; !ok {
			return domain.Share{}, fmt.Errorf("%w: target board does not exist", domain.ErrValidation)
		}
	}
	if _, exists := m.shares[share.ID]; exists {
		return domain.Share{}, domain.ErrConflict
	}
	for _, existing := range m.shares {
		if existing.Slug == share.Slug {
			return domain.Share{}, domain.ErrConflict
		}
	}
	stored := cloneShare(share)
	m.shares[stored.ID] = stored
	return cloneShare(stored), nil
}

func (m *MemStore) UpdateShare(_ context.Context, share domain.Share) (domain.Share, error) {
	share.Slug = strings.TrimSpace(share.Slug)
	share.Name = strings.TrimSpace(share.Name)
	if share.Slug == "" || share.Name == "" {
		return domain.Share{}, fmt.Errorf("%w: share slug and name are required", domain.ErrValidation)
	}
	if err := validateMemShareParameters(share.Parameters); err != nil {
		return domain.Share{}, err
	}
	if share.UpdatedAt.IsZero() {
		share.UpdatedAt = time.Now().UTC()
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	existing, ok := m.shares[share.ID]
	if !ok {
		return domain.Share{}, domain.ErrNotFound
	}
	for id, other := range m.shares {
		if id != share.ID && other.Slug == share.Slug {
			return domain.Share{}, domain.ErrConflict
		}
	}
	existing.Slug = share.Slug
	existing.Name = share.Name
	existing.Parameters = cloneShare(share).Parameters
	existing.UpdatedAt = share.UpdatedAt
	m.shares[share.ID] = existing
	return cloneShare(existing), nil
}

func (m *MemStore) DeleteShare(_ context.Context, id uuid.UUID) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	if _, ok := m.shares[id]; !ok {
		return domain.ErrNotFound
	}
	delete(m.shares, id)
	return nil
}

func (m *MemStore) DeleteSharesByEntity(_ context.Context, entityType domain.ShareEntityType, entityID uuid.UUID) error {
	if !entityType.IsValid() {
		return fmt.Errorf("%w: invalid share entityType %q", domain.ErrValidation, entityType)
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.deleteSharesByEntityLocked(entityType, entityID)
	return nil
}

func (m *MemStore) DeleteTeamSharesByCreator(_ context.Context, teamID, userID uuid.UUID) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	for id, sh := range m.shares {
		if sh.CreatedBy == nil || *sh.CreatedBy != userID {
			continue
		}
		belongs := false
		switch {
		case sh.WebsiteID != nil:
			if w, ok := m.websites[*sh.WebsiteID]; ok && w.TeamID != nil && *w.TeamID == teamID {
				belongs = true
			}
		case sh.LinkID != nil:
			if l, ok := m.links[*sh.LinkID]; ok && l.TeamID != nil && *l.TeamID == teamID {
				belongs = true
			}
		case sh.PixelID != nil:
			if px, ok := m.pixels[*sh.PixelID]; ok && px.TeamID != nil && *px.TeamID == teamID {
				belongs = true
			}
		case sh.BoardID != nil:
			if b, ok := m.boards[*sh.BoardID]; ok && b.TeamID != nil && *b.TeamID == teamID {
				belongs = true
			}
		}
		if belongs {
			delete(m.shares, id)
		}
	}
	return nil
}

func (m *MemStore) PruneExpiredPhase7Data(_ context.Context, cutoff time.Time) (int64, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	var deleted int64

	for k, ch := range m.replayChunks {
		if _, saved := m.savedReplays[memReplayVisitKey{websiteID: k.websiteID, visitID: k.visitID}]; saved {
			continue
		}
		if ch.CreatedAt.Before(cutoff) {
			delete(m.replayChunks, k)
			deleted++
		}
	}

	keptHeatmap := m.heatmapEvents[:0]
	for _, ev := range m.heatmapEvents {
		if ev.CreatedAt.Before(cutoff) {
			deleted++
			continue
		}
		keptHeatmap = append(keptHeatmap, ev)
	}
	clear(m.heatmapEvents[len(keptHeatmap):])
	m.heatmapEvents = keptHeatmap

	remainingIssues := make(map[uuid.UUID]bool)
	keptErrEvents := m.errorEvents[:0]
	for _, ev := range m.errorEvents {
		if ev.CreatedAt.Before(cutoff) {
			deleted++
			continue
		}
		remainingIssues[ev.IssueID] = true
		keptErrEvents = append(keptErrEvents, ev)
	}
	clear(m.errorEvents[len(keptErrEvents):])
	m.errorEvents = keptErrEvents

	for id, issue := range m.errorIssues {
		if issue.LastSeenAt.Before(cutoff) && !remainingIssues[id] {
			delete(m.errorIssues, id)
			if fpMap := m.errorIssueByFP[issue.WebsiteID]; fpMap != nil {
				delete(fpMap, issue.Fingerprint)
			}
			deleted++
		}
	}

	for k := range m.errorRateLimits {
		if k.bucketMinute.Before(cutoff) {
			delete(m.errorRateLimits, k)
			deleted++
		}
	}

	return deleted, nil
}
