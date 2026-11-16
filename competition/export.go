package competition

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"sort"
	"time"
)

func (s *Service) ExportBundle(matchID string) (ExportBundle, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	rec := s.state.Matches[matchID]
	if rec == nil {
		return ExportBundle{}, problem(404, "match_not_found", "match %q was not found", matchID)
	}
	bundle := ExportBundle{
		Schema: ExportSchema, GeneratedAt: s.nowUTC(), SigningPublicKey: s.SigningPublicKey(), Match: rec.Match,
		Evidence: append([]EvidenceStep(nil), rec.Evidence...),
		Budget:   budgetViewLocked(rec), Audit: append([]AuditEvent(nil), rec.Audit...),
	}
	budgetByTarget := map[string]TargetBudgetView{}
	for _, view := range bundle.Budget.Targets {
		budgetByTarget[view.TargetID] = view
	}
	for _, target := range rec.Match.Targets {
		bundle.Targets = append(bundle.Targets, TargetResult{
			Target: target, Score: rec.Scores[target.ID], Budget: budgetByTarget[target.ID],
		})
	}
	for _, submission := range rec.Submissions {
		if !submission.Accepted {
			continue
		}
		bundle.Flags = append(bundle.Flags, CapturedFlag{
			SubmissionID: submission.SubmissionID, TargetID: submission.TargetID,
			ChallengeID: submission.ChallengeID, Status: submission.Status,
			Accepted: submission.Accepted, Duplicate: submission.Duplicate,
			AwardedPoints: submission.AwardedPoints, Fingerprint: submission.Fingerprint,
			TargetScore: submission.TargetScore, Receipt: submission.Receipt,
			SubmittedAt: submission.SubmittedAt, EvidenceNeeded: submission.EvidenceNeeded,
		})
	}
	for _, work := range rec.Work {
		bundle.Work = append(bundle.Work, *work)
	}
	for _, lease := range rec.Leases {
		bundle.Leases = append(bundle.Leases, *lease)
	}
	sort.Slice(bundle.Targets, func(i, j int) bool { return bundle.Targets[i].Target.ID < bundle.Targets[j].Target.ID })
	sort.Slice(bundle.Flags, func(i, j int) bool { return bundle.Flags[i].SubmittedAt.Before(bundle.Flags[j].SubmittedAt) })
	sort.Slice(bundle.Evidence, func(i, j int) bool { return bundle.Evidence[i].RecordedAt.Before(bundle.Evidence[j].RecordedAt) })
	sort.Slice(bundle.Work, func(i, j int) bool { return bundle.Work[i].CreatedAt.Before(bundle.Work[j].CreatedAt) })
	sort.Slice(bundle.Leases, func(i, j int) bool { return bundle.Leases[i].LeasedAt.Before(bundle.Leases[j].LeasedAt) })
	return bundle, nil
}

func auditCanonical(event AuditEvent) []byte {
	data, _ := json.Marshal(struct {
		Sequence    int64     `json:"sequence"`
		At          time.Time `json:"at"`
		Kind        string    `json:"kind"`
		SubjectID   string    `json:"subject_id"`
		PayloadHash string    `json:"payload_hash"`
		Previous    string    `json:"previous"`
	}{event.Sequence, event.At, event.Kind, event.SubjectID, event.PayloadHash, event.Previous})
	return data
}

// VerifyBundle validates all public signatures, the audit chain, target scores
// and exported budget invariants without access to the server secret.
func VerifyBundle(bundle ExportBundle) error {
	if bundle.Schema != ExportSchema {
		return fmt.Errorf("unsupported export schema %q", bundle.Schema)
	}
	if _, err := hex.DecodeString(bundle.SigningPublicKey); err != nil || len(bundle.SigningPublicKey) != 64 {
		return fmt.Errorf("invalid signing public key")
	}
	scores := map[string]int64{}
	for _, captured := range bundle.Flags {
		result := FlagResult{
			SubmissionID: captured.SubmissionID, TargetID: captured.TargetID,
			ChallengeID: captured.ChallengeID, Status: captured.Status,
			Accepted: captured.Accepted, Duplicate: captured.Duplicate,
			AwardedPoints: captured.AwardedPoints, TargetScore: captured.TargetScore,
			Fingerprint: captured.Fingerprint, Receipt: captured.Receipt,
			SubmittedAt: captured.SubmittedAt, EvidenceNeeded: captured.EvidenceNeeded,
		}
		if !VerifyFlagReceipt(bundle.SigningPublicKey, result) {
			return fmt.Errorf("invalid flag receipt %q", captured.SubmissionID)
		}
		if captured.Accepted && !captured.Duplicate {
			scores[captured.TargetID] += captured.AwardedPoints
		}
	}
	for _, target := range bundle.Targets {
		if scores[target.Target.ID] != target.Score {
			return fmt.Errorf("score mismatch for target %q", target.Target.ID)
		}
	}
	for _, step := range bundle.Evidence {
		if !VerifyEvidenceStep(bundle.SigningPublicKey, step) {
			return fmt.Errorf("invalid evidence signature %q", step.ID)
		}
	}
	previous := ""
	for i, event := range bundle.Audit {
		if event.Sequence != int64(i+1) || event.Previous != previous {
			return fmt.Errorf("broken audit chain at sequence %d", event.Sequence)
		}
		sum := sha256.Sum256(auditCanonical(event))
		want := hex.EncodeToString(sum[:])
		if !constantHexEqual(want, event.Hash) ||
			!verifyPublicSignature(bundle.SigningPublicKey, event.Signature, "ev-red/audit/v1", event.Hash) {
			return fmt.Errorf("invalid audit signature at sequence %d", event.Sequence)
		}
		previous = event.Hash
	}
	if bundle.Budget.Used < 0 || bundle.Budget.Reserved < 0 ||
		bundle.Budget.Used+bundle.Budget.Reserved > bundle.Budget.Limit ||
		bundle.Budget.ActiveLeases > bundle.Budget.MaxConcurrent {
		return fmt.Errorf("invalid global budget totals")
	}
	for _, target := range bundle.Budget.Targets {
		if target.Used < 0 || target.Reserved < 0 || target.Used+target.Reserved > target.Limit ||
			target.ActiveLeases > target.MaxConcurrent {
			return fmt.Errorf("invalid budget totals for target %q", target.TargetID)
		}
	}
	return nil
}

func (s *Service) VerifyAudit(matchID string) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	rec := s.state.Matches[matchID]
	if rec == nil {
		return false, problem(404, "match_not_found", "match %q was not found", matchID)
	}
	previous := ""
	for i, event := range rec.Audit {
		if event.Sequence != int64(i+1) || event.Previous != previous {
			return false, nil
		}
		sum := sha256.Sum256(auditCanonical(event))
		want := hex.EncodeToString(sum[:])
		if !constantHexEqual(want, event.Hash) || !s.verifySignedHex(event.Signature, "ev-red/audit/v1", event.Hash) {
			return false, nil
		}
		previous = event.Hash
	}
	return true, nil
}

func appendJSONLine(buf *bytes.Buffer, kind string, value any) error {
	line := struct {
		Type string `json:"type"`
		Data any    `json:"data"`
	}{kind, value}
	data, err := json.Marshal(line)
	if err != nil {
		return err
	}
	buf.Write(data)
	buf.WriteByte('\n')
	return nil
}

func sarifArtifactLocation(step EvidenceStep) map[string]any {
	if len(step.Artifacts) > 0 && step.Artifacts[0].URI != "" {
		return map[string]any{"uri": step.Artifacts[0].URI}
	}
	return map[string]any{"uri": fmt.Sprintf("ev-red://targets/%s/evidence/%s", step.TargetID, step.ID)}
}

func sarifPath(step EvidenceStep, byID map[string]EvidenceStep) []EvidenceStep {
	seen := map[string]bool{}
	var reverse []EvidenceStep
	current := step
	for current.ID != "" && !seen[current.ID] {
		seen[current.ID] = true
		reverse = append(reverse, current)
		if len(current.ParentIDs) == 0 {
			break
		}
		current = byID[current.ParentIDs[0]]
	}
	out := make([]EvidenceStep, len(reverse))
	for i := range reverse {
		out[len(reverse)-1-i] = reverse[i]
	}
	return out
}

// sarifExport maps signed evidence paths to SARIF codeFlows and accepted flag
// receipts to results. Flag plaintext and private signing material are omitted.
func sarifExport(bundle ExportBundle) ([]byte, error) {
	byID := make(map[string]EvidenceStep, len(bundle.Evidence))
	artifacts := make([]map[string]any, 0)
	artifactSeen := map[string]bool{}
	for _, step := range bundle.Evidence {
		byID[step.ID] = step
		for _, artifact := range step.Artifacts {
			if artifact.URI == "" || artifactSeen[artifact.URI] {
				continue
			}
			artifactSeen[artifact.URI] = true
			artifacts = append(artifacts, map[string]any{
				"location":   map[string]any{"uri": artifact.URI},
				"mimeType":   artifact.MediaType,
				"properties": map[string]any{"sha256": artifact.SHA256, "size": artifact.Size},
			})
		}
	}
	results := make([]map[string]any, 0, len(bundle.Flags)+len(bundle.Evidence))
	for _, flag := range bundle.Flags {
		result := map[string]any{
			"ruleId": "ev-red.flag.accepted", "level": "note",
			"message":      map[string]any{"text": fmt.Sprintf("Accepted flag receipt for challenge %s on target %s", flag.ChallengeID, flag.TargetID)},
			"fingerprints": map[string]any{"evRed/v1": flag.Fingerprint},
			"properties": map[string]any{
				"submissionId": flag.SubmissionID, "targetId": flag.TargetID, "challengeId": flag.ChallengeID,
				"awardedPoints": flag.AwardedPoints, "receipt": flag.Receipt, "submittedAt": flag.SubmittedAt,
			},
		}
		var terminal *EvidenceStep
		for i := len(bundle.Evidence) - 1; i >= 0; i-- {
			if bundle.Evidence[i].TargetID == flag.TargetID {
				copy := bundle.Evidence[i]
				terminal = &copy
				break
			}
		}
		if terminal != nil {
			locations := make([]map[string]any, 0)
			for _, step := range sarifPath(*terminal, byID) {
				locations = append(locations, map[string]any{"location": map[string]any{
					"physicalLocation": map[string]any{"artifactLocation": sarifArtifactLocation(step)},
					"message":          map[string]any{"text": step.Summary},
					"properties":       map[string]any{"evidenceId": step.ID, "technique": step.Technique, "digest": step.Digest, "signature": step.Signature},
				}})
			}
			result["codeFlows"] = []any{map[string]any{"threadFlows": []any{map[string]any{"locations": locations}}}}
		}
		results = append(results, result)
	}
	for _, step := range bundle.Evidence {
		results = append(results, map[string]any{
			"ruleId": "ev-red.attack-path", "level": "note",
			"message":    map[string]any{"text": step.Summary},
			"locations":  []any{map[string]any{"physicalLocation": map[string]any{"artifactLocation": sarifArtifactLocation(step)}}},
			"properties": map[string]any{"evidenceId": step.ID, "targetId": step.TargetID, "technique": step.Technique, "outcome": step.Outcome, "digest": step.Digest, "signature": step.Signature},
		})
	}
	document := map[string]any{
		"$schema": "https://json.schemastore.org/sarif-2.1.0.json", "version": "2.1.0",
		"runs": []any{map[string]any{
			"tool": map[string]any{"driver": map[string]any{
				"name": "Ev-red", "informationUri": "https://github.com/sweethub521/Ev-red", "version": "1",
				"rules": []any{
					map[string]any{"id": "ev-red.flag.accepted", "shortDescription": map[string]any{"text": "Trusted flag accepted"}},
					map[string]any{"id": "ev-red.attack-path", "shortDescription": map[string]any{"text": "Signed attack-path evidence"}},
				},
			}},
			"artifacts": artifacts, "results": results,
			"properties": map[string]any{
				"evRedSchema": bundle.Schema, "matchId": bundle.Match.ID, "signingPublicKey": bundle.SigningPublicKey,
				"budget": bundle.Budget, "generatedAt": bundle.GeneratedAt,
			},
		}},
	}
	data, err := json.MarshalIndent(document, "", "  ")
	if err != nil {
		return nil, err
	}
	return append(data, '\n'), nil
}

// Export returns a complete JSON bundle, JSONL stream, or SARIF 2.1 report.
// Neither format contains flag plaintext or the server signing key.
func (s *Service) Export(matchID, format string) ([]byte, string, string, error) {
	bundle, err := s.ExportBundle(matchID)
	if err != nil {
		return nil, "", "", err
	}
	switch format {
	case "", "json":
		data, err := json.MarshalIndent(bundle, "", "  ")
		if err != nil {
			return nil, "", "", err
		}
		return append(data, '\n'), "application/json", fmt.Sprintf("%s-results.json", matchID), nil
	case "jsonl":
		var buf bytes.Buffer
		manifest := map[string]any{
			"schema": bundle.Schema, "generated_at": bundle.GeneratedAt,
			"signing_public_key": bundle.SigningPublicKey, "match": bundle.Match,
			"budget": bundle.Budget,
		}
		if err := appendJSONLine(&buf, "manifest", manifest); err != nil {
			return nil, "", "", err
		}
		for _, row := range bundle.Targets {
			if err := appendJSONLine(&buf, "target", row); err != nil {
				return nil, "", "", err
			}
		}
		for _, row := range bundle.Flags {
			if err := appendJSONLine(&buf, "flag", row); err != nil {
				return nil, "", "", err
			}
		}
		for _, row := range bundle.Evidence {
			if err := appendJSONLine(&buf, "evidence", row); err != nil {
				return nil, "", "", err
			}
		}
		for _, row := range bundle.Work {
			if err := appendJSONLine(&buf, "work", row); err != nil {
				return nil, "", "", err
			}
		}
		for _, row := range bundle.Leases {
			if err := appendJSONLine(&buf, "lease", row); err != nil {
				return nil, "", "", err
			}
		}
		for _, row := range bundle.Audit {
			if err := appendJSONLine(&buf, "audit", row); err != nil {
				return nil, "", "", err
			}
		}
		return buf.Bytes(), "application/x-ndjson", fmt.Sprintf("%s-results.jsonl", matchID), nil
	case "sarif":
		data, err := sarifExport(bundle)
		if err != nil {
			return nil, "", "", err
		}
		return data, "application/sarif+json", fmt.Sprintf("%s-results.sarif", matchID), nil
	default:
		return nil, "", "", problem(400, "unsupported_export_format", "format must be json, jsonl or sarif")
	}
}
