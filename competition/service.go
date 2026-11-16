package competition

import (
	"bytes"
	"crypto/ed25519"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"
)

const stateVersion = 1

var identifierPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:-]{0,127}$`)

type ServiceError struct {
	Status  int
	Code    string
	Message string
}

func (e *ServiceError) Error() string { return e.Message }

func problem(status int, code, format string, args ...any) error {
	return &ServiceError{Status: status, Code: code, Message: fmt.Sprintf(format, args...)}
}

type flagDefinition struct {
	ID          string     `json:"id"`
	TargetID    string     `json:"target_id"`
	ChallengeID string     `json:"challenge_id"`
	Digest      string     `json:"digest"`
	Points      int64      `json:"points"`
	ValidFrom   *time.Time `json:"valid_from,omitempty"`
	ValidUntil  *time.Time `json:"valid_until,omitempty"`
	Signature   string     `json:"signature"`
}

type flagSubmissionRecord struct {
	FlagResult
	FlagID  string `json:"flag_id,omitempty"`
	Claimed bool   `json:"claimed"`
}

type matchRecord struct {
	Match       Match                  `json:"match"`
	FlagDefs    []flagDefinition       `json:"flag_definitions"`
	Submissions []flagSubmissionRecord `json:"flag_submissions"`
	Evidence    []EvidenceStep         `json:"evidence"`
	Work        map[string]*WorkItem    `json:"work"`
	Leases      map[string]*Lease       `json:"leases"`
	Scores      map[string]int64        `json:"scores"`
	Audit       []AuditEvent            `json:"audit"`
}

type persistentState struct {
	Version int                     `json:"version"`
	Matches map[string]*matchRecord `json:"matches"`
	MAC     string                  `json:"mac"`
}

type Service struct {
	mu        sync.Mutex
	secret    []byte
	signing   ed25519.PrivateKey
	publicKey ed25519.PublicKey
	statePath string
	state     persistentState
	now       func() time.Time
}

// New creates an in-memory competition service. Production integrations should
// use Open so state and the signing key survive process restarts.
func New(secret []byte) (*Service, error) {
	if len(secret) < 32 {
		return nil, errors.New("competition signing key must contain at least 32 bytes")
	}
	seedHash := sha256.New()
	writeLengthPrefixed(seedHash, "ev-red/ed25519-seed/v1", string(secret))
	signing := ed25519.NewKeyFromSeed(seedHash.Sum(nil))
	return &Service{
		secret: append([]byte(nil), secret...),
		signing: signing,
		publicKey: append(ed25519.PublicKey(nil), signing.Public().(ed25519.PublicKey)...),
		state: persistentState{Version: stateVersion, Matches: map[string]*matchRecord{}},
		now:   time.Now,
	}, nil
}

// Open creates or loads a durable service rooted at dir. The key and state are
// owner-readable only; flag plaintext is never persisted.
func Open(dir string) (*Service, error) {
	if strings.TrimSpace(dir) == "" {
		return nil, errors.New("competition data directory is required")
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, fmt.Errorf("create competition data directory: %w", err)
	}
	if err := os.Chmod(dir, 0o700); err != nil {
		return nil, fmt.Errorf("protect competition data directory: %w", err)
	}
	keyPath := filepath.Join(dir, "signing.key")
	key, err := os.ReadFile(keyPath)
	if errors.Is(err, os.ErrNotExist) {
		key = make([]byte, 32)
		if _, err := rand.Read(key); err != nil {
			return nil, fmt.Errorf("generate competition signing key: %w", err)
		}
		if err := os.WriteFile(keyPath, key, 0o600); err != nil {
			return nil, fmt.Errorf("write competition signing key: %w", err)
		}
	} else if err != nil {
		return nil, fmt.Errorf("read competition signing key: %w", err)
	}
	if len(key) < 32 {
		return nil, errors.New("competition signing key is shorter than 32 bytes")
	}
	if err := os.Chmod(keyPath, 0o600); err != nil {
		return nil, fmt.Errorf("protect competition signing key: %w", err)
	}
	s, err := New(key)
	if err != nil {
		return nil, err
	}
	s.statePath = filepath.Join(dir, "state.json")
	data, err := os.ReadFile(s.statePath)
	if errors.Is(err, os.ErrNotExist) {
		return s, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read competition state: %w", err)
	}
	if err := json.Unmarshal(data, &s.state); err != nil {
		return nil, fmt.Errorf("decode competition state: %w", err)
	}
	if s.state.Version != stateVersion {
		return nil, fmt.Errorf("unsupported competition state version %d", s.state.Version)
	}
	mac := s.state.MAC
	if mac == "" || !constantHexEqual(mac, s.stateMACLocked()) {
		return nil, errors.New("competition state authentication failed")
	}
	if s.state.Matches == nil {
		s.state.Matches = map[string]*matchRecord{}
	}
	for _, rec := range s.state.Matches {
		rec.initMaps()
	}
	return s, nil
}

func (r *matchRecord) initMaps() {
	if r.Work == nil {
		r.Work = map[string]*WorkItem{}
	}
	if r.Leases == nil {
		r.Leases = map[string]*Lease{}
	}
	if r.Scores == nil {
		r.Scores = map[string]int64{}
	}
}

func (s *Service) persistLocked() error {
	if s.statePath == "" {
		return nil
	}
	s.state.MAC = s.stateMACLocked()
	data, err := json.MarshalIndent(s.state, "", "  ")
	if err != nil {
		return fmt.Errorf("encode competition state: %w", err)
	}
	tmp := s.statePath + ".tmp"
	if err := os.WriteFile(tmp, append(data, '\n'), 0o600); err != nil {
		return fmt.Errorf("write competition state: %w", err)
	}
	if err := os.Rename(tmp, s.statePath); err != nil {
		return fmt.Errorf("replace competition state: %w", err)
	}
	return os.Chmod(s.statePath, 0o600)
}

func (s *Service) stateMACLocked() string {
	mac := s.state.MAC
	s.state.MAC = ""
	data, _ := json.Marshal(s.state)
	s.state.MAC = mac
	return s.keyedHex("ev-red/state/v1", string(data))
}

func (s *Service) nowUTC() time.Time { return s.now().UTC() }

func randomID(prefix string) (string, error) {
	b := make([]byte, 12)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return prefix + hex.EncodeToString(b), nil
}

func validIdentifier(v string) bool { return identifierPattern.MatchString(v) }

func normalizeFlag(v string) (string, error) {
	v = strings.TrimSuffix(v, "\r\n")
	v = strings.TrimSuffix(v, "\n")
	if v == "" || len(v) > 4096 {
		return "", errors.New("flag length must be between 1 and 4096 bytes")
	}
	if strings.ContainsRune(v, 0) {
		return "", errors.New("flag contains a NUL byte")
	}
	return v, nil
}

func writeLengthPrefixed(h interface{ Write([]byte) (int, error) }, parts ...string) {
	var n [8]byte
	for _, part := range parts {
		binary.BigEndian.PutUint64(n[:], uint64(len(part)))
		_, _ = h.Write(n[:])
		_, _ = h.Write([]byte(part))
	}
}

func (s *Service) keyedHex(purpose string, parts ...string) string {
	h := hmac.New(sha256.New, s.secret)
	writeLengthPrefixed(h, append([]string{purpose}, parts...)...)
	return hex.EncodeToString(h.Sum(nil))
}

func (s *Service) signHex(purpose string, parts ...string) string {
	var message bytes.Buffer
	writeLengthPrefixed(&message, append([]string{purpose}, parts...)...)
	return hex.EncodeToString(ed25519.Sign(s.signing, message.Bytes()))
}

func (s *Service) verifySignedHex(signature, purpose string, parts ...string) bool {
	return verifyPublicSignature(s.SigningPublicKey(), signature, purpose, parts...)
}

func verifyPublicSignature(publicKeyHex, signature, purpose string, parts ...string) bool {
	publicKey, err := hex.DecodeString(publicKeyHex)
	if err != nil || len(publicKey) != ed25519.PublicKeySize {
		return false
	}
	decoded, err := hex.DecodeString(signature)
	if err != nil {
		return false
	}
	var message bytes.Buffer
	writeLengthPrefixed(&message, append([]string{purpose}, parts...)...)
	return ed25519.Verify(ed25519.PublicKey(publicKey), message.Bytes(), decoded)
}

func (s *Service) SigningPublicKey() string { return hex.EncodeToString(s.publicKey) }

func (s *Service) flagDigest(matchID, targetID, challengeID, flag string) string {
	return s.keyedHex("ev-red/flag/v1", matchID, targetID, challengeID, flag)
}

func (s *Service) signFlagDefinition(matchID string, def flagDefinition) string {
	from, until := "", ""
	if def.ValidFrom != nil {
		from = def.ValidFrom.UTC().Format(time.RFC3339Nano)
	}
	if def.ValidUntil != nil {
		until = def.ValidUntil.UTC().Format(time.RFC3339Nano)
	}
	return s.keyedHex("ev-red/flag-definition/v1", matchID, def.ID, def.TargetID,
		def.ChallengeID, def.Digest, fmt.Sprint(def.Points), from, until)
}

func (s *Service) verifyFlagDefinition(matchID string, def flagDefinition) bool {
	return constantHexEqual(s.signFlagDefinition(matchID, def), def.Signature)
}

func constantHexEqual(a, b string) bool {
	ab, aerr := hex.DecodeString(a)
	bb, berr := hex.DecodeString(b)
	if aerr != nil || berr != nil || len(ab) != len(bb) {
		return false
	}
	return subtle.ConstantTimeCompare(ab, bb) == 1
}

func validateMatchRequest(req CreateMatchRequest) error {
	m := req.Match
	if !validIdentifier(m.ID) {
		return problem(400, "invalid_match_id", "match id must be a stable identifier")
	}
	if strings.TrimSpace(m.Name) == "" {
		return problem(400, "invalid_match_name", "match name is required")
	}
	if m.StartsAt != nil && m.EndsAt != nil && !m.EndsAt.After(*m.StartsAt) {
		return problem(400, "invalid_match_window", "ends_at must be after starts_at")
	}
	if m.Budget.TotalCredits <= 0 || m.Budget.MaxConcurrent <= 0 {
		return problem(400, "invalid_budget", "positive total_credits and max_concurrent are required")
	}
	if m.Budget.TotalCredits > 1_000_000_000_000 || m.Budget.MaxConcurrent > 10000 {
		return problem(400, "invalid_budget", "budget values exceed supported limits")
	}
	if m.Budget.DefaultLeaseTTLSeconds < 0 || m.Budget.DefaultLeaseTTLSeconds > 86400 {
		return problem(400, "invalid_budget", "default_lease_ttl_seconds must be between 1 and 86400 when set")
	}
	if len(m.Targets) == 0 {
		return problem(400, "targets_required", "at least one target is required")
	}
	targets := map[string]bool{}
	for _, target := range m.Targets {
		if !validIdentifier(target.ID) || strings.TrimSpace(target.Name) == "" {
			return problem(400, "invalid_target", "every target needs a valid id and name")
		}
		if targets[target.ID] {
			return problem(400, "duplicate_target", "target %q is duplicated", target.ID)
		}
		targets[target.ID] = true
		if target.Weight <= 0 || target.Weight > 1_000_000 || target.CreditLimit <= 0 || target.MaxConcurrent <= 0 || target.MaxConcurrent > 10000 {
			return problem(400, "invalid_target_budget", "target %q needs positive weight, credit_limit and max_concurrent", target.ID)
		}
		if target.CreditLimit > m.Budget.TotalCredits {
			return problem(400, "invalid_target_budget", "target %q credit_limit exceeds the match budget", target.ID)
		}
	}
	flagIDs := map[string]bool{}
	for _, flag := range req.Flags {
		if !validIdentifier(flag.ID) || !validIdentifier(flag.ChallengeID) || !targets[flag.TargetID] {
			return problem(400, "invalid_flag_seed", "flag %q has an invalid id, challenge or target", flag.ID)
		}
		if flagIDs[flag.ID] || flag.Points <= 0 || flag.Points > 1_000_000_000_000 {
			return problem(400, "invalid_flag_seed", "flag ids must be unique and points must be positive")
		}
		flagIDs[flag.ID] = true
		if _, err := normalizeFlag(flag.Value); err != nil {
			return problem(400, "invalid_flag_seed", "flag %q: %v", flag.ID, err)
		}
		if flag.ValidFrom != nil && flag.ValidUntil != nil && !flag.ValidUntil.After(*flag.ValidFrom) {
			return problem(400, "invalid_flag_window", "flag %q valid_until must be after valid_from", flag.ID)
		}
	}
	return nil
}

func (s *Service) CreateMatch(req CreateMatchRequest) (Match, error) {
	if err := validateMatchRequest(req); err != nil {
		return Match{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, exists := s.state.Matches[req.Match.ID]; exists {
		return Match{}, problem(409, "match_exists", "match %q already exists", req.Match.ID)
	}
	now := s.nowUTC()
	if req.Match.Budget.DefaultLeaseTTLSeconds == 0 {
		req.Match.Budget.DefaultLeaseTTLSeconds = 300
	}
	rec := &matchRecord{
		Match:  Match{MatchSpec: req.Match, State: MatchDraft, CreatedAt: now, UpdatedAt: now},
		Work:   map[string]*WorkItem{},
		Leases: map[string]*Lease{},
		Scores: map[string]int64{},
	}
	for _, target := range req.Match.Targets {
		rec.Scores[target.ID] = 0
	}
	for _, seed := range req.Flags {
		flag, _ := normalizeFlag(seed.Value)
		def := flagDefinition{
			ID: seed.ID, TargetID: seed.TargetID, ChallengeID: seed.ChallengeID,
			Digest: s.flagDigest(req.Match.ID, seed.TargetID, seed.ChallengeID, flag),
			Points: seed.Points, ValidFrom: seed.ValidFrom, ValidUntil: seed.ValidUntil,
		}
		def.Signature = s.signFlagDefinition(req.Match.ID, def)
		rec.FlagDefs = append(rec.FlagDefs, def)
	}
	s.appendAuditLocked(rec, "match.created", req.Match.ID, req.Match)
	s.state.Matches[req.Match.ID] = rec
	if err := s.persistLocked(); err != nil {
		delete(s.state.Matches, req.Match.ID)
		return Match{}, err
	}
	return rec.Match, nil
}

func (s *Service) ListMatches() []Match {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]Match, 0, len(s.state.Matches))
	for _, rec := range s.state.Matches {
		out = append(out, rec.Match)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].CreatedAt.Before(out[j].CreatedAt) })
	return out
}

func (s *Service) GetMatch(id string) (Match, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	rec := s.state.Matches[id]
	if rec == nil {
		return Match{}, problem(404, "match_not_found", "match %q was not found", id)
	}
	return rec.Match, nil
}

func (s *Service) StartMatch(id string) (Match, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	rec := s.state.Matches[id]
	if rec == nil {
		return Match{}, problem(404, "match_not_found", "match %q was not found", id)
	}
	if rec.Match.State != MatchDraft {
		return Match{}, problem(409, "invalid_match_state", "only a draft match can be started")
	}
	now := s.nowUTC()
	if rec.Match.StartsAt != nil && now.Before(*rec.Match.StartsAt) {
		return Match{}, problem(409, "match_not_open", "the configured start time has not arrived")
	}
	if rec.Match.EndsAt != nil && !now.Before(*rec.Match.EndsAt) {
		return Match{}, problem(409, "match_closed", "the configured end time has passed")
	}
	rec.Match.State, rec.Match.StartedAt, rec.Match.UpdatedAt = MatchRunning, &now, now
	s.appendAuditLocked(rec, "match.started", id, rec.Match)
	if err := s.persistLocked(); err != nil {
		return Match{}, err
	}
	return rec.Match, nil
}

func (s *Service) FinishMatch(id string) (Match, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	rec := s.state.Matches[id]
	if rec == nil {
		return Match{}, problem(404, "match_not_found", "match %q was not found", id)
	}
	if rec.Match.State != MatchRunning {
		return Match{}, problem(409, "invalid_match_state", "only a running match can be finished")
	}
	now := s.nowUTC()
	for _, lease := range rec.Leases {
		if lease.State == "active" {
			lease.State = "cancelled"
			if work := rec.Work[lease.WorkID]; work != nil && work.State == "leased" {
				work.State, work.UpdatedAt = "cancelled", now
			}
		}
	}
	rec.Match.State, rec.Match.FinishedAt, rec.Match.UpdatedAt = MatchFinished, &now, now
	s.appendAuditLocked(rec, "match.finished", id, rec.Match)
	if err := s.persistLocked(); err != nil {
		return Match{}, err
	}
	return rec.Match, nil
}

func (s *Service) runningRecordLocked(id string, now time.Time) (*matchRecord, error) {
	rec := s.state.Matches[id]
	if rec == nil {
		return nil, problem(404, "match_not_found", "match %q was not found", id)
	}
	if rec.Match.State != MatchRunning {
		return nil, problem(409, "match_not_running", "match %q is not running", id)
	}
	if rec.Match.StartsAt != nil && now.Before(*rec.Match.StartsAt) {
		return nil, problem(409, "match_not_open", "the competition window has not opened")
	}
	if rec.Match.EndsAt != nil && !now.Before(*rec.Match.EndsAt) {
		return nil, problem(409, "match_closed", "the competition window has closed")
	}
	return rec, nil
}

func targetByID(rec *matchRecord, id string) (TargetSpec, bool) {
	for _, target := range rec.Match.Targets {
		if target.ID == id {
			return target, true
		}
	}
	return TargetSpec{}, false
}

func (s *Service) appendAuditLocked(rec *matchRecord, kind, subject string, payload any) {
	now := s.nowUTC()
	payloadBytes, _ := json.Marshal(payload)
	payloadSum := sha256.Sum256(payloadBytes)
	prev := ""
	if len(rec.Audit) > 0 {
		prev = rec.Audit[len(rec.Audit)-1].Hash
	}
	event := AuditEvent{
		Sequence: int64(len(rec.Audit) + 1), At: now, Kind: kind, SubjectID: subject,
		PayloadHash: hex.EncodeToString(payloadSum[:]), Previous: prev,
	}
	h := sha256.New()
	_, _ = h.Write(auditCanonical(event))
	event.Hash = hex.EncodeToString(h.Sum(nil))
	event.Signature = s.signHex("ev-red/audit/v1", event.Hash)
	rec.Audit = append(rec.Audit, event)
}
