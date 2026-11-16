package competition

import (
	"encoding/json"
	"sort"
	"strings"
	"time"
)

type budgetAccumulator struct {
	used     int64
	reserved int64
	active   int
}

func budgetState(rec *matchRecord) (budgetAccumulator, map[string]budgetAccumulator) {
	global := budgetAccumulator{}
	perTarget := map[string]budgetAccumulator{}
	for _, lease := range rec.Leases {
		entry := perTarget[lease.TargetID]
		switch lease.State {
		case "active":
			global.reserved += lease.ReservedCredits
			global.active++
			entry.reserved += lease.ReservedCredits
			entry.active++
		case "completed", "failed":
			global.used += lease.ActualCost
			entry.used += lease.ActualCost
		}
		perTarget[lease.TargetID] = entry
	}
	return global, perTarget
}

func budgetViewLocked(rec *matchRecord) BudgetView {
	global, perTarget := budgetState(rec)
	view := BudgetView{
		Limit: rec.Match.Budget.TotalCredits, Used: global.used, Reserved: global.reserved,
		Remaining:    rec.Match.Budget.TotalCredits - global.used - global.reserved,
		ActiveLeases: global.active, MaxConcurrent: rec.Match.Budget.MaxConcurrent,
	}
	for _, target := range rec.Match.Targets {
		state := perTarget[target.ID]
		view.Targets = append(view.Targets, TargetBudgetView{
			TargetID: target.ID, Limit: target.CreditLimit, Used: state.used,
			Reserved: state.reserved, Remaining: target.CreditLimit - state.used - state.reserved,
			ActiveLeases: state.active, MaxConcurrent: target.MaxConcurrent,
			SchedulingWeight: target.Weight,
		})
	}
	sort.Slice(view.Targets, func(i, j int) bool { return view.Targets[i].TargetID < view.Targets[j].TargetID })
	return view
}

func (s *Service) Budget(matchID string) (BudgetView, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	rec := s.state.Matches[matchID]
	if rec == nil {
		return BudgetView{}, problem(404, "match_not_found", "match %q was not found", matchID)
	}
	if rec.Match.State == MatchRunning && s.expireLeasesLocked(rec, s.nowUTC()) > 0 {
		if err := s.persistLocked(); err != nil {
			return BudgetView{}, err
		}
	}
	return budgetViewLocked(rec), nil
}

func (s *Service) EnqueueWork(matchID string, input WorkInput) (WorkItem, error) {
	if !validIdentifier(input.TargetID) || strings.TrimSpace(input.Kind) == "" {
		return WorkItem{}, problem(400, "invalid_work", "target_id and kind are required")
	}
	if input.Cost <= 0 || input.Priority < -1000 || input.Priority > 1000 {
		return WorkItem{}, problem(400, "invalid_work", "cost must be positive and priority must be between -1000 and 1000")
	}
	if input.ID != "" && !validIdentifier(input.ID) {
		return WorkItem{}, problem(400, "invalid_work_id", "work id must be a stable identifier")
	}
	if _, err := json.Marshal(input.Payload); err != nil {
		return WorkItem{}, problem(400, "invalid_work_payload", "payload is not JSON serializable: %v", err)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.nowUTC()
	rec, err := s.runningRecordLocked(matchID, now)
	if err != nil {
		return WorkItem{}, err
	}
	target, ok := targetByID(rec, input.TargetID)
	if !ok {
		return WorkItem{}, problem(404, "target_not_found", "target %q was not found", input.TargetID)
	}
	if input.Cost > target.CreditLimit || input.Cost > rec.Match.Budget.TotalCredits {
		return WorkItem{}, problem(400, "work_exceeds_budget", "work cost exceeds its target or match budget")
	}
	id := input.ID
	if id == "" {
		id, err = randomID("work_")
		if err != nil {
			return WorkItem{}, err
		}
	}
	if _, exists := rec.Work[id]; exists {
		return WorkItem{}, problem(409, "work_exists", "work %q already exists", id)
	}
	work := &WorkItem{
		ID: id, TargetID: input.TargetID, Kind: input.Kind, Cost: input.Cost,
		Priority: input.Priority, Payload: input.Payload, State: "queued",
		CreatedAt: now, UpdatedAt: now,
	}
	rec.Work[id] = work
	rec.Match.UpdatedAt = now
	s.appendAuditLocked(rec, "work.queued", id, work)
	if err := s.persistLocked(); err != nil {
		return WorkItem{}, err
	}
	return *work, nil
}

// CancelWork compensates a failed native task creation. The work item remains
// in the signed audit/export stream but can no longer be leased.
func (s *Service) CancelWork(matchID, workID, note string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	rec := s.state.Matches[matchID]
	if rec == nil {
		return problem(404, "match_not_found", "match %q was not found", matchID)
	}
	work := rec.Work[workID]
	if work == nil {
		return problem(404, "work_not_found", "work %q was not found", workID)
	}
	if work.State != "queued" {
		return problem(409, "work_not_queued", "work %q is %s", workID, work.State)
	}
	now := s.nowUTC()
	work.State, work.UpdatedAt = "cancelled", now
	rec.Match.UpdatedAt = now
	s.appendAuditLocked(rec, "work.cancelled", workID, map[string]any{"work": work, "note": note})
	return s.persistLocked()
}

func (s *Service) expireLeasesLocked(rec *matchRecord, now time.Time) int {
	expired := 0
	for _, lease := range rec.Leases {
		if lease.State != "active" || lease.ExpiresAt.After(now) {
			continue
		}
		lease.State = "expired"
		if work := rec.Work[lease.WorkID]; work != nil && work.State == "leased" {
			work.State, work.UpdatedAt = "queued", now
		}
		expired++
		s.appendAuditLocked(rec, "lease.expired", lease.ID, lease)
	}
	return expired
}

type targetCandidate struct {
	target  TargetSpec
	work    *WorkItem
	service int64
}

func betterWork(a, b *WorkItem) bool {
	if b == nil {
		return true
	}
	if a.Priority != b.Priority {
		return a.Priority > b.Priority
	}
	if !a.CreatedAt.Equal(b.CreatedAt) {
		return a.CreatedAt.Before(b.CreatedAt)
	}
	return a.ID < b.ID
}

func betterTarget(a, b *targetCandidate) bool {
	if b == nil {
		return true
	}
	// Weighted least-service scheduling. Cross multiplication avoids floats and
	// gives each target service proportional to its configured weight.
	left := a.service * b.target.Weight
	right := b.service * a.target.Weight
	if left != right {
		return left < right
	}
	if a.work.Priority != b.work.Priority {
		return a.work.Priority > b.work.Priority
	}
	if !a.work.CreatedAt.Equal(b.work.CreatedAt) {
		return a.work.CreatedAt.Before(b.work.CreatedAt)
	}
	return a.target.ID < b.target.ID
}

func (s *Service) NextLease(matchID string, request LeaseRequest) (*Lease, error) {
	if request.TTLSeconds < 0 || request.TTLSeconds > 86400 {
		return nil, problem(400, "invalid_lease_ttl", "ttl_seconds must be between 1 and 86400 when set")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.nowUTC()
	rec, err := s.runningRecordLocked(matchID, now)
	if err != nil {
		return nil, err
	}
	expired := s.expireLeasesLocked(rec, now)
	global, perTarget := budgetState(rec)
	if global.active >= rec.Match.Budget.MaxConcurrent || global.used+global.reserved >= rec.Match.Budget.TotalCredits {
		if expired > 0 {
			if err := s.persistLocked(); err != nil {
				return nil, err
			}
		}
		return nil, nil
	}

	var selected *targetCandidate
	for _, target := range rec.Match.Targets {
		state := perTarget[target.ID]
		if state.active >= target.MaxConcurrent || state.used+state.reserved >= target.CreditLimit {
			continue
		}
		var candidate *WorkItem
		for _, work := range rec.Work {
			if work.State != "queued" || work.TargetID != target.ID {
				continue
			}
			if global.used+global.reserved+work.Cost > rec.Match.Budget.TotalCredits ||
				state.used+state.reserved+work.Cost > target.CreditLimit {
				continue
			}
			if betterWork(work, candidate) {
				candidate = work
			}
		}
		if candidate == nil {
			continue
		}
		current := &targetCandidate{target: target, work: candidate, service: state.used + state.reserved}
		if betterTarget(current, selected) {
			selected = current
		}
	}
	if selected == nil {
		if expired > 0 {
			if err := s.persistLocked(); err != nil {
				return nil, err
			}
		}
		return nil, nil
	}
	ttl := request.TTLSeconds
	if ttl == 0 {
		ttl = rec.Match.Budget.DefaultLeaseTTLSeconds
	}
	if ttl < 1 || ttl > 86400 {
		return nil, problem(400, "invalid_lease_ttl", "ttl_seconds must be between 1 and 86400")
	}
	id, err := randomID("lease_")
	if err != nil {
		return nil, err
	}
	lease := &Lease{
		ID: id, WorkID: selected.work.ID, TargetID: selected.target.ID,
		ReservedCredits: selected.work.Cost, LeasedAt: now,
		ExpiresAt: now.Add(time.Duration(ttl) * time.Second), State: "active",
	}
	rec.Leases[id] = lease
	selected.work.State = "leased"
	selected.work.Attempts++
	selected.work.LastLease = id
	selected.work.UpdatedAt = now
	rec.Match.UpdatedAt = now
	s.appendAuditLocked(rec, "lease.created", id, lease)
	if err := s.persistLocked(); err != nil {
		return nil, err
	}
	copy := *lease
	return &copy, nil
}

// ActiveLease verifies that a persisted ARTEX binding still owns the lease it
// was admitted with. Expired leases are requeued before the answer is returned.
func (s *Service) ActiveLease(matchID, leaseID, workID string) bool {
	_, ok := s.ActiveLeaseDetails(matchID, leaseID, workID)
	return ok
}

// ActiveLeaseDetails returns a copy suitable for restoring native heartbeat
// monitors after an ARTEX restart.
func (s *Service) ActiveLeaseDetails(matchID, leaseID, workID string) (Lease, bool) {
	if matchID == "" || leaseID == "" || workID == "" {
		return Lease{}, false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	rec := s.state.Matches[matchID]
	if rec == nil || rec.Match.State != MatchRunning {
		return Lease{}, false
	}
	now := s.nowUTC()
	if (rec.Match.StartsAt != nil && now.Before(*rec.Match.StartsAt)) ||
		(rec.Match.EndsAt != nil && !now.Before(*rec.Match.EndsAt)) {
		return Lease{}, false
	}
	if s.expireLeasesLocked(rec, now) > 0 {
		_ = s.persistLocked()
	}
	lease := rec.Leases[leaseID]
	if lease == nil || lease.State != "active" || lease.WorkID != workID {
		return Lease{}, false
	}
	return *lease, true
}

// RenewLease extends an active reservation without changing its reserved cost.
func (s *Service) RenewLease(matchID, leaseID string, request RenewLeaseRequest) (Lease, error) {
	if request.TTLSeconds < 1 || request.TTLSeconds > 86400 {
		return Lease{}, problem(400, "invalid_lease_ttl", "ttl_seconds must be between 1 and 86400")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.nowUTC()
	rec, err := s.runningRecordLocked(matchID, now)
	if err != nil {
		return Lease{}, err
	}
	expired := s.expireLeasesLocked(rec, now)
	lease := rec.Leases[leaseID]
	if lease == nil {
		if expired > 0 {
			_ = s.persistLocked()
		}
		return Lease{}, problem(404, "lease_not_found", "lease %q was not found", leaseID)
	}
	if lease.State != "active" {
		if expired > 0 {
			_ = s.persistLocked()
		}
		return Lease{}, problem(409, "lease_not_active", "lease %q is %s", leaseID, lease.State)
	}
	lease.ExpiresAt = now.Add(time.Duration(request.TTLSeconds) * time.Second)
	rec.Match.UpdatedAt = now
	s.appendAuditLocked(rec, "lease.renewed", lease.ID, lease)
	if err := s.persistLocked(); err != nil {
		return Lease{}, err
	}
	return *lease, nil
}

// ReleaseLease requeues work when ARTEX cannot open the corresponding native
// task admission gate after the scheduler has selected it.
func (s *Service) ReleaseLease(matchID, leaseID, note string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	rec := s.state.Matches[matchID]
	if rec == nil {
		return problem(404, "match_not_found", "match %q was not found", matchID)
	}
	lease := rec.Leases[leaseID]
	if lease == nil {
		return problem(404, "lease_not_found", "lease %q was not found", leaseID)
	}
	if lease.State != "active" {
		return problem(409, "lease_not_active", "lease %q is %s", leaseID, lease.State)
	}
	now := s.nowUTC()
	lease.State, lease.CompletedAt = "cancelled", &now
	if work := rec.Work[lease.WorkID]; work != nil && work.State == "leased" {
		work.State, work.UpdatedAt = "queued", now
	}
	rec.Match.UpdatedAt = now
	s.appendAuditLocked(rec, "lease.released", lease.ID, map[string]any{"lease": lease, "note": note})
	return s.persistLocked()
}

func (s *Service) CompleteLease(matchID, leaseID string, request CompleteLeaseRequest) (Lease, error) {
	if request.ActualCost < 0 {
		return Lease{}, problem(400, "invalid_actual_cost", "actual_cost cannot be negative")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.nowUTC()
	rec, err := s.runningRecordLocked(matchID, now)
	if err != nil {
		return Lease{}, err
	}
	expired := s.expireLeasesLocked(rec, now)
	lease := rec.Leases[leaseID]
	if lease == nil {
		if expired > 0 {
			if err := s.persistLocked(); err != nil {
				return Lease{}, err
			}
		}
		return Lease{}, problem(404, "lease_not_found", "lease %q was not found", leaseID)
	}
	if lease.State != "active" {
		if expired > 0 {
			if err := s.persistLocked(); err != nil {
				return Lease{}, err
			}
		}
		return Lease{}, problem(409, "lease_not_active", "lease %q is %s", leaseID, lease.State)
	}
	if request.ActualCost > lease.ReservedCredits {
		return Lease{}, problem(409, "budget_overrun", "actual_cost cannot exceed reserved credits")
	}
	state := "failed"
	if request.Success {
		state = "completed"
	}
	lease.State, lease.ActualCost, lease.CompletedAt = state, request.ActualCost, &now
	if work := rec.Work[lease.WorkID]; work != nil {
		work.State, work.ActualCost, work.UpdatedAt = state, request.ActualCost, now
	}
	rec.Match.UpdatedAt = now
	s.appendAuditLocked(rec, "lease."+state, lease.ID, map[string]any{
		"lease": lease, "note": request.Note,
	})
	if err := s.persistLocked(); err != nil {
		return Lease{}, err
	}
	return *lease, nil
}
