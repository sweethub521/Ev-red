package competition

import "time"

const ExportSchema = "ev-red.results/v1"

type MatchState string

const (
	MatchDraft    MatchState = "draft"
	MatchRunning  MatchState = "running"
	MatchFinished MatchState = "finished"
)

type Rules struct {
	RequireEvidenceForFlag bool `json:"require_evidence_for_flag"`
}

type BudgetSpec struct {
	TotalCredits           int64 `json:"total_credits"`
	MaxConcurrent          int   `json:"max_concurrent"`
	DefaultLeaseTTLSeconds int   `json:"default_lease_ttl_seconds"`
}

type TargetSpec struct {
	ID            string   `json:"id"`
	Name          string   `json:"name"`
	Scope         []string `json:"scope,omitempty"`
	Weight        int64    `json:"weight"`
	CreditLimit   int64    `json:"credit_limit"`
	MaxConcurrent int      `json:"max_concurrent"`
}

type MatchSpec struct {
	ID       string       `json:"id"`
	Name     string       `json:"name"`
	StartsAt *time.Time   `json:"starts_at,omitempty"`
	EndsAt   *time.Time   `json:"ends_at,omitempty"`
	Rules    Rules        `json:"rules"`
	Budget   BudgetSpec   `json:"budget"`
	Targets  []TargetSpec `json:"targets"`
}

type FlagSeed struct {
	ID          string     `json:"id"`
	TargetID    string     `json:"target_id"`
	ChallengeID string     `json:"challenge_id"`
	Value       string     `json:"value"`
	Points      int64      `json:"points"`
	ValidFrom   *time.Time `json:"valid_from,omitempty"`
	ValidUntil  *time.Time `json:"valid_until,omitempty"`
}

type CreateMatchRequest struct {
	Match MatchSpec  `json:"match"`
	Flags []FlagSeed `json:"flags"`
}

type Match struct {
	MatchSpec
	State      MatchState `json:"state"`
	CreatedAt  time.Time  `json:"created_at"`
	UpdatedAt  time.Time  `json:"updated_at"`
	StartedAt  *time.Time `json:"started_at,omitempty"`
	FinishedAt *time.Time `json:"finished_at,omitempty"`
}

type FlagSubmission struct {
	TargetID    string `json:"target_id"`
	ChallengeID string `json:"challenge_id"`
	Flag        string `json:"flag"`
}

type FlagResult struct {
	SubmissionID   string    `json:"submission_id"`
	TargetID       string    `json:"target_id"`
	ChallengeID    string    `json:"challenge_id"`
	Status         string    `json:"status"`
	Accepted       bool      `json:"accepted"`
	Duplicate      bool      `json:"duplicate"`
	AwardedPoints  int64     `json:"awarded_points"`
	TargetScore    int64     `json:"target_score"`
	Fingerprint    string    `json:"fingerprint"`
	Receipt        string    `json:"receipt"`
	SubmittedAt    time.Time `json:"submitted_at"`
	EvidenceNeeded bool      `json:"evidence_needed,omitempty"`
}

type ArtifactRef struct {
	URI       string `json:"uri"`
	SHA256    string `json:"sha256"`
	MediaType string `json:"media_type,omitempty"`
	Size      int64  `json:"size,omitempty"`
}

type EvidenceInput struct {
	TargetID   string        `json:"target_id"`
	ParentIDs  []string      `json:"parent_ids,omitempty"`
	FromAsset  string        `json:"from_asset"`
	ToAsset    string        `json:"to_asset"`
	Technique  string        `json:"technique"`
	Summary    string        `json:"summary"`
	Outcome    string        `json:"outcome,omitempty"`
	ObservedAt *time.Time    `json:"observed_at,omitempty"`
	Artifacts  []ArtifactRef `json:"artifacts"`
}

type EvidenceStep struct {
	ID         string        `json:"id"`
	TargetID   string        `json:"target_id"`
	ParentIDs  []string      `json:"parent_ids,omitempty"`
	FromAsset  string        `json:"from_asset"`
	ToAsset    string        `json:"to_asset"`
	Technique  string        `json:"technique"`
	Summary    string        `json:"summary"`
	Outcome    string        `json:"outcome,omitempty"`
	ObservedAt time.Time     `json:"observed_at"`
	RecordedAt time.Time     `json:"recorded_at"`
	Artifacts  []ArtifactRef `json:"artifacts"`
	Digest     string        `json:"digest"`
	Signature  string        `json:"signature"`
}

type EvidenceResult struct {
	Step           EvidenceStep `json:"step"`
	ReleasedPoints int64        `json:"released_points"`
}

type WorkInput struct {
	ID       string `json:"id,omitempty"`
	TargetID string `json:"target_id"`
	Kind     string `json:"kind"`
	Cost     int64  `json:"cost"`
	Priority int    `json:"priority"`
	Payload  any    `json:"payload,omitempty"`
}

type WorkItem struct {
	ID         string    `json:"id"`
	TargetID   string    `json:"target_id"`
	Kind       string    `json:"kind"`
	Cost       int64     `json:"cost"`
	Priority   int       `json:"priority"`
	Payload    any       `json:"payload,omitempty"`
	State      string    `json:"state"`
	CreatedAt  time.Time `json:"created_at"`
	UpdatedAt  time.Time `json:"updated_at"`
	Attempts   int       `json:"attempts"`
	LastLease  string    `json:"last_lease_id,omitempty"`
	ActualCost int64     `json:"actual_cost,omitempty"`
}

type Lease struct {
	ID              string     `json:"id"`
	WorkID          string     `json:"work_id"`
	TargetID        string     `json:"target_id"`
	ReservedCredits int64      `json:"reserved_credits"`
	LeasedAt        time.Time  `json:"leased_at"`
	ExpiresAt       time.Time  `json:"expires_at"`
	CompletedAt     *time.Time `json:"completed_at,omitempty"`
	State           string     `json:"state"`
	ActualCost      int64      `json:"actual_cost,omitempty"`
}

type LeaseRequest struct {
	TTLSeconds int `json:"ttl_seconds,omitempty"`
}

type RenewLeaseRequest struct {
	TTLSeconds int `json:"ttl_seconds"`
}

type CompleteLeaseRequest struct {
	ActualCost int64  `json:"actual_cost"`
	Success    bool   `json:"success"`
	Note       string `json:"note,omitempty"`
}

type TargetBudgetView struct {
	TargetID         string `json:"target_id"`
	Limit            int64  `json:"limit"`
	Used             int64  `json:"used"`
	Reserved         int64  `json:"reserved"`
	Remaining        int64  `json:"remaining"`
	ActiveLeases     int    `json:"active_leases"`
	MaxConcurrent    int    `json:"max_concurrent"`
	SchedulingWeight int64  `json:"scheduling_weight"`
}

type BudgetView struct {
	Limit         int64              `json:"limit"`
	Used          int64              `json:"used"`
	Reserved      int64              `json:"reserved"`
	Remaining     int64              `json:"remaining"`
	ActiveLeases  int                `json:"active_leases"`
	MaxConcurrent int                `json:"max_concurrent"`
	Targets       []TargetBudgetView `json:"targets"`
}

type AuditEvent struct {
	Sequence    int64     `json:"sequence"`
	At          time.Time `json:"at"`
	Kind        string    `json:"kind"`
	SubjectID   string    `json:"subject_id,omitempty"`
	PayloadHash string    `json:"payload_hash"`
	Previous    string    `json:"previous,omitempty"`
	Hash        string    `json:"hash"`
	Signature   string    `json:"signature"`
}

type CapturedFlag struct {
	SubmissionID   string    `json:"submission_id"`
	TargetID       string    `json:"target_id"`
	ChallengeID    string    `json:"challenge_id"`
	Status         string    `json:"status"`
	Accepted       bool      `json:"accepted"`
	Duplicate      bool      `json:"duplicate"`
	AwardedPoints  int64     `json:"awarded_points"`
	TargetScore    int64     `json:"target_score"`
	Fingerprint    string    `json:"fingerprint"`
	Receipt        string    `json:"receipt"`
	SubmittedAt    time.Time `json:"submitted_at"`
	EvidenceNeeded bool      `json:"evidence_needed,omitempty"`
}

type TargetResult struct {
	Target TargetSpec       `json:"target"`
	Score  int64            `json:"score"`
	Budget TargetBudgetView `json:"budget"`
}

type ExportBundle struct {
	Schema           string         `json:"schema"`
	GeneratedAt      time.Time      `json:"generated_at"`
	SigningPublicKey string         `json:"signing_public_key"`
	Match            Match          `json:"match"`
	Targets          []TargetResult `json:"targets"`
	Flags            []CapturedFlag `json:"flags"`
	Evidence         []EvidenceStep `json:"evidence"`
	Work             []WorkItem     `json:"work"`
	Leases           []Lease        `json:"leases"`
	Budget           BudgetView     `json:"budget"`
	Audit            []AuditEvent   `json:"audit"`
}
