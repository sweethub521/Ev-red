package competition

import (
	"encoding/json"
	"strings"
	"time"
)

func flagReceiptPayload(result FlagResult) []byte {
	payload, _ := json.Marshal(struct {
		SubmissionID   string    `json:"submission_id"`
		TargetID       string    `json:"target_id"`
		ChallengeID    string    `json:"challenge_id"`
		Status         string    `json:"status"`
		Accepted       bool      `json:"accepted"`
		Duplicate      bool      `json:"duplicate"`
		AwardedPoints  int64     `json:"awarded_points"`
		TargetScore    int64     `json:"target_score"`
		Fingerprint    string    `json:"fingerprint"`
		SubmittedAt    time.Time `json:"submitted_at"`
		EvidenceNeeded bool      `json:"evidence_needed"`
	}{
		result.SubmissionID, result.TargetID, result.ChallengeID, result.Status,
		result.Accepted, result.Duplicate, result.AwardedPoints, result.TargetScore,
		result.Fingerprint, result.SubmittedAt, result.EvidenceNeeded,
	})
	return payload
}

func (s *Service) signFlagResult(result FlagResult) string {
	return s.signHex("ev-red/flag-receipt/v1", string(flagReceiptPayload(result)))
}

// VerifyFlagReceipt lets offline consumers check that a result was issued by
// this service and was not modified after issuance.
func (s *Service) VerifyFlagReceipt(result FlagResult) bool {
	return VerifyFlagReceipt(s.SigningPublicKey(), result)
}

// VerifyFlagReceipt verifies a receipt with the public key included in an
// export bundle; it does not require access to the server secret.
func VerifyFlagReceipt(publicKey string, result FlagResult) bool {
	return verifyPublicSignature(publicKey, result.Receipt, "ev-red/flag-receipt/v1", string(flagReceiptPayload(result)))
}

func flagActiveAt(def flagDefinition, at time.Time) bool {
	if def.ValidFrom != nil && at.Before(*def.ValidFrom) {
		return false
	}
	if def.ValidUntil != nil && !at.Before(*def.ValidUntil) {
		return false
	}
	return true
}

func (s *Service) SubmitFlag(matchID string, input FlagSubmission) (FlagResult, error) {
	flag, err := normalizeFlag(input.Flag)
	if err != nil {
		return FlagResult{}, problem(400, "invalid_flag", "%v", err)
	}
	if !validIdentifier(input.TargetID) || !validIdentifier(input.ChallengeID) {
		return FlagResult{}, problem(400, "invalid_submission", "target_id and challenge_id must be valid identifiers")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.nowUTC()
	rec, err := s.runningRecordLocked(matchID, now)
	if err != nil {
		return FlagResult{}, err
	}
	if _, ok := targetByID(rec, input.TargetID); !ok {
		return FlagResult{}, problem(404, "target_not_found", "target %q was not found", input.TargetID)
	}
	submissionID, err := randomID("sub_")
	if err != nil {
		return FlagResult{}, err
	}
	fingerprint := s.keyedHex("ev-red/flag-fingerprint/v1", matchID, input.TargetID, input.ChallengeID, flag)
	candidate := s.flagDigest(matchID, input.TargetID, input.ChallengeID, flag)

	matched := -1
	// Compare every candidate in the challenge before deciding. This avoids the
	// most obvious early-return timing oracle and keeps stored flags HMAC-only.
	for i := range rec.FlagDefs {
		def := rec.FlagDefs[i]
		eligible := s.verifyFlagDefinition(matchID, def) && def.TargetID == input.TargetID &&
			def.ChallengeID == input.ChallengeID && flagActiveAt(def, now)
		equal := constantHexEqual(candidate, def.Digest)
		if eligible && equal {
			matched = i
		}
	}

	result := FlagResult{
		SubmissionID: submissionID, TargetID: input.TargetID, ChallengeID: input.ChallengeID,
		Status: "rejected", Fingerprint: fingerprint, SubmittedAt: now,
		TargetScore: rec.Scores[input.TargetID],
	}
	record := flagSubmissionRecord{FlagResult: result}
	if matched >= 0 {
		def := rec.FlagDefs[matched]
		record.FlagID = def.ID
		result.Accepted = true
		for i := range rec.Submissions {
			previous := rec.Submissions[i]
			if previous.Accepted && previous.FlagID == def.ID {
				result.Status = "duplicate"
				result.Duplicate = true
				break
			}
		}
		if !result.Duplicate {
			if rec.Match.Rules.RequireEvidenceForFlag && !s.hasCompleteEvidencePathLocked(rec, input.TargetID) {
				result.Status = "accepted_pending_evidence"
				result.EvidenceNeeded = true
			} else {
				result.Status = "accepted"
				result.AwardedPoints = def.Points
				rec.Scores[input.TargetID] += def.Points
				result.TargetScore = rec.Scores[input.TargetID]
				record.Claimed = true
			}
		}
	}
	result.Receipt = s.signFlagResult(result)
	record.FlagResult = result
	rec.Submissions = append(rec.Submissions, record)
	rec.Match.UpdatedAt = now
	s.appendAuditLocked(rec, "flag."+strings.ReplaceAll(result.Status, "accepted_", ""), submissionID, result)
	if err := s.persistLocked(); err != nil {
		return FlagResult{}, err
	}
	return result, nil
}

func (s *Service) releasePendingFlagsLocked(rec *matchRecord, targetID string) int64 {
	if !s.hasCompleteEvidencePathLocked(rec, targetID) {
		return 0
	}
	var released int64
	now := s.nowUTC()
	for i := range rec.Submissions {
		sub := &rec.Submissions[i]
		if sub.TargetID != targetID || sub.Status != "accepted_pending_evidence" || sub.Claimed {
			continue
		}
		for _, def := range rec.FlagDefs {
			if def.ID != sub.FlagID || !s.verifyFlagDefinition(rec.Match.ID, def) {
				continue
			}
			sub.Status = "accepted"
			sub.EvidenceNeeded = false
			sub.AwardedPoints = def.Points
			sub.Claimed = true
			rec.Scores[targetID] += def.Points
			sub.TargetScore = rec.Scores[targetID]
			sub.Receipt = s.signFlagResult(sub.FlagResult)
			released += def.Points
			s.appendAuditLocked(rec, "flag.evidence_settled", sub.SubmissionID, map[string]any{
				"submission_id": sub.SubmissionID, "target_id": targetID,
				"awarded_points": def.Points, "settled_at": now,
			})
			break
		}
	}
	return released
}
