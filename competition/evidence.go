package competition

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"sort"
	"strings"
	"time"
)

func evidencePayload(step EvidenceStep) []byte {
	payload, _ := json.Marshal(struct {
		ID         string        `json:"id"`
		TargetID   string        `json:"target_id"`
		ParentIDs  []string      `json:"parent_ids"`
		FromAsset  string        `json:"from_asset"`
		ToAsset    string        `json:"to_asset"`
		Technique  string        `json:"technique"`
		Summary    string        `json:"summary"`
		Outcome    string        `json:"outcome"`
		ObservedAt time.Time     `json:"observed_at"`
		RecordedAt time.Time     `json:"recorded_at"`
		Artifacts  []ArtifactRef `json:"artifacts"`
	}{
		step.ID, step.TargetID, step.ParentIDs, step.FromAsset, step.ToAsset,
		step.Technique, step.Summary, step.Outcome, step.ObservedAt, step.RecordedAt,
		step.Artifacts,
	})
	return payload
}

func (s *Service) signEvidence(step *EvidenceStep) {
	sum := sha256.Sum256(evidencePayload(*step))
	step.Digest = hex.EncodeToString(sum[:])
	step.Signature = s.signHex("ev-red/evidence/v1", step.Digest)
}

// VerifyEvidenceStep checks both the canonical content digest and the service
// signature. Artifact bytes are verified separately by comparing their SHA-256.
func (s *Service) VerifyEvidenceStep(step EvidenceStep) bool {
	return VerifyEvidenceStep(s.SigningPublicKey(), step)
}

// VerifyEvidenceStep verifies an exported evidence record with the bundle's
// public key.
func VerifyEvidenceStep(publicKey string, step EvidenceStep) bool {
	digest, signature := step.Digest, step.Signature
	step.Digest, step.Signature = "", ""
	sum := sha256.Sum256(evidencePayload(step))
	wantDigest := hex.EncodeToString(sum[:])
	return constantHexEqual(wantDigest, digest) &&
		verifyPublicSignature(publicKey, signature, "ev-red/evidence/v1", digest)
}

func validSHA256(v string) bool {
	if len(v) != 64 {
		return false
	}
	_, err := hex.DecodeString(v)
	return err == nil
}

func (s *Service) RecordEvidence(matchID string, input EvidenceInput) (EvidenceResult, error) {
	if !validIdentifier(input.TargetID) {
		return EvidenceResult{}, problem(400, "invalid_target", "target_id must be a valid identifier")
	}
	if strings.TrimSpace(input.FromAsset) == "" || strings.TrimSpace(input.ToAsset) == "" ||
		strings.TrimSpace(input.Technique) == "" || strings.TrimSpace(input.Summary) == "" {
		return EvidenceResult{}, problem(400, "invalid_evidence", "from_asset, to_asset, technique and summary are required")
	}
	if input.Outcome != "" && input.Outcome != "access" && input.Outcome != "objective" && input.Outcome != "flag" {
		return EvidenceResult{}, problem(400, "invalid_outcome", "outcome must be access, objective or flag")
	}
	if len(input.Artifacts) == 0 {
		return EvidenceResult{}, problem(400, "artifact_required", "at least one hashed artifact is required")
	}
	for i := range input.Artifacts {
		input.Artifacts[i].SHA256 = strings.ToLower(input.Artifacts[i].SHA256)
		if !validSHA256(input.Artifacts[i].SHA256) || strings.TrimSpace(input.Artifacts[i].URI) == "" || input.Artifacts[i].Size < 0 {
			return EvidenceResult{}, problem(400, "invalid_artifact", "every artifact needs a URI, a SHA-256 digest and a non-negative size")
		}
	}
	parentSet := map[string]bool{}
	for _, id := range input.ParentIDs {
		if !validIdentifier(id) || parentSet[id] {
			return EvidenceResult{}, problem(400, "invalid_parent", "parent ids must be valid and unique")
		}
		parentSet[id] = true
	}
	sort.Strings(input.ParentIDs)

	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.nowUTC()
	rec, err := s.runningRecordLocked(matchID, now)
	if err != nil {
		return EvidenceResult{}, err
	}
	if _, ok := targetByID(rec, input.TargetID); !ok {
		return EvidenceResult{}, problem(404, "target_not_found", "target %q was not found", input.TargetID)
	}
	parents := map[string]EvidenceStep{}
	for _, step := range rec.Evidence {
		parents[step.ID] = step
	}
	for _, id := range input.ParentIDs {
		parent, ok := parents[id]
		if !ok {
			return EvidenceResult{}, problem(400, "parent_not_found", "evidence parent %q was not found", id)
		}
		if !s.VerifyEvidenceStep(parent) {
			return EvidenceResult{}, problem(409, "invalid_parent_signature", "evidence parent %q failed signature verification", id)
		}
		if parent.TargetID != input.TargetID {
			return EvidenceResult{}, problem(400, "cross_target_parent", "evidence parents must belong to the same target")
		}
	}
	observed := now
	if input.ObservedAt != nil {
		observed = input.ObservedAt.UTC()
		if observed.After(now.Add(5 * time.Minute)) {
			return EvidenceResult{}, problem(400, "future_evidence", "observed_at is too far in the future")
		}
	}
	id, err := randomID("ev_")
	if err != nil {
		return EvidenceResult{}, err
	}
	step := EvidenceStep{
		ID: id, TargetID: input.TargetID, ParentIDs: input.ParentIDs,
		FromAsset: input.FromAsset, ToAsset: input.ToAsset, Technique: input.Technique,
		Summary: input.Summary, Outcome: input.Outcome, ObservedAt: observed,
		RecordedAt: now, Artifacts: input.Artifacts,
	}
	s.signEvidence(&step)
	rec.Evidence = append(rec.Evidence, step)
	released := s.releasePendingFlagsLocked(rec, input.TargetID)
	rec.Match.UpdatedAt = now
	s.appendAuditLocked(rec, "evidence.recorded", step.ID, map[string]any{
		"id": step.ID, "target_id": step.TargetID, "digest": step.Digest,
		"parents": step.ParentIDs, "released_points": released,
	})
	if err := s.persistLocked(); err != nil {
		return EvidenceResult{}, err
	}
	return EvidenceResult{Step: step, ReleasedPoints: released}, nil
}

func (s *Service) hasCompleteEvidencePathLocked(rec *matchRecord, targetID string) bool {
	steps := map[string]EvidenceStep{}
	terminals := []EvidenceStep{}
	for _, step := range rec.Evidence {
		if step.TargetID != targetID || !s.VerifyEvidenceStep(step) {
			continue
		}
		steps[step.ID] = step
		if step.Outcome == "flag" || step.Outcome == "objective" {
			terminals = append(terminals, step)
		}
	}
	var reachesRoot func(string, map[string]bool) bool
	reachesRoot = func(id string, visiting map[string]bool) bool {
		step, ok := steps[id]
		if !ok || visiting[id] {
			return false
		}
		if len(step.ParentIDs) == 0 {
			return true
		}
		visiting[id] = true
		defer delete(visiting, id)
		for _, parent := range step.ParentIDs {
			if reachesRoot(parent, visiting) {
				return true
			}
		}
		return false
	}
	for _, terminal := range terminals {
		if reachesRoot(terminal.ID, map[string]bool{}) {
			return true
		}
	}
	return false
}
