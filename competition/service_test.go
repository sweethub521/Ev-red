package competition

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func newTestService(t *testing.T, requireEvidence bool) (*Service, *time.Time) {
	t.Helper()
	secret := bytes.Repeat([]byte{0x42}, 32)
	service, err := New(secret)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 11, 16, 12, 0, 0, 0, time.UTC)
	service.now = func() time.Time { return now }
	request := CreateMatchRequest{
		Match: MatchSpec{
			ID: "finals-2026", Name: "Finals", Rules: Rules{RequireEvidenceForFlag: requireEvidence},
			Budget: BudgetSpec{TotalCredits: 60, MaxConcurrent: 1, DefaultLeaseTTLSeconds: 30},
			Targets: []TargetSpec{
				{ID: "alpha", Name: "Alpha", Scope: []string{"alpha.example"}, Weight: 1, CreditLimit: 60, MaxConcurrent: 1},
				{ID: "beta", Name: "Beta", Scope: []string{"beta.example"}, Weight: 3, CreditLimit: 60, MaxConcurrent: 1},
			},
		},
		Flags: []FlagSeed{{ID: "flag-alpha", TargetID: "alpha", ChallengeID: "web", Value: "flag{trusted}", Points: 100}},
	}
	if _, err := service.CreateMatch(request); err != nil {
		t.Fatal(err)
	}
	if _, err := service.StartMatch(request.Match.ID); err != nil {
		t.Fatal(err)
	}
	return service, &now
}

func TestFlagValidationReceiptDuplicateAndRedaction(t *testing.T) {
	service, _ := newTestService(t, false)
	wrong, err := service.SubmitFlag("finals-2026", FlagSubmission{TargetID: "alpha", ChallengeID: "web", Flag: "flag{wrong}"})
	if err != nil {
		t.Fatal(err)
	}
	if wrong.Accepted || wrong.Status != "rejected" || !service.VerifyFlagReceipt(wrong) {
		t.Fatalf("unexpected rejected result: %#v", wrong)
	}

	accepted, err := service.SubmitFlag("finals-2026", FlagSubmission{TargetID: "alpha", ChallengeID: "web", Flag: "flag{trusted}\n"})
	if err != nil {
		t.Fatal(err)
	}
	if !accepted.Accepted || accepted.Duplicate || accepted.AwardedPoints != 100 || accepted.TargetScore != 100 {
		t.Fatalf("unexpected accepted result: %#v", accepted)
	}
	if !service.VerifyFlagReceipt(accepted) {
		t.Fatal("valid receipt was rejected")
	}
	tampered := accepted
	tampered.AwardedPoints++
	if service.VerifyFlagReceipt(tampered) {
		t.Fatal("tampered receipt was accepted")
	}

	duplicate, err := service.SubmitFlag("finals-2026", FlagSubmission{TargetID: "alpha", ChallengeID: "web", Flag: "flag{trusted}"})
	if err != nil {
		t.Fatal(err)
	}
	if !duplicate.Accepted || !duplicate.Duplicate || duplicate.AwardedPoints != 0 || duplicate.TargetScore != 100 {
		t.Fatalf("unexpected duplicate result: %#v", duplicate)
	}

	data, _, _, err := service.Export("finals-2026", "json")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), "flag{trusted}") || strings.Contains(string(data), "flag{wrong}") {
		t.Fatal("export leaked flag plaintext")
	}
	if ok, err := service.VerifyAudit("finals-2026"); err != nil || !ok {
		t.Fatalf("audit verification failed: ok=%v err=%v", ok, err)
	}
	bundle, err := service.ExportBundle("finals-2026")
	if err != nil {
		t.Fatal(err)
	}
	if err := VerifyBundle(bundle); err != nil {
		t.Fatalf("public bundle verification failed: %v", err)
	}
	bundle.Targets[0].Score++
	if err := VerifyBundle(bundle); err == nil {
		t.Fatal("tampered bundle score was accepted")
	}
}

func TestEvidenceGatesScoreAndIsSigned(t *testing.T) {
	service, _ := newTestService(t, true)
	pending, err := service.SubmitFlag("finals-2026", FlagSubmission{TargetID: "alpha", ChallengeID: "web", Flag: "flag{trusted}"})
	if err != nil {
		t.Fatal(err)
	}
	if pending.Status != "accepted_pending_evidence" || pending.AwardedPoints != 0 || !pending.EvidenceNeeded {
		t.Fatalf("expected pending evidence, got %#v", pending)
	}
	artifact := func(uri, body string) ArtifactRef {
		sum := sha256.Sum256([]byte(body))
		return ArtifactRef{URI: uri, SHA256: hex.EncodeToString(sum[:]), MediaType: "text/plain", Size: int64(len(body))}
	}
	root, err := service.RecordEvidence("finals-2026", EvidenceInput{
		TargetID: "alpha", FromAsset: "internet", ToAsset: "alpha.example", Technique: "initial-access",
		Summary: "reachable service", Outcome: "access", Artifacts: []ArtifactRef{artifact("traffic://1", "GET /")},
	})
	if err != nil {
		t.Fatal(err)
	}
	if root.ReleasedPoints != 0 || !service.VerifyEvidenceStep(root.Step) {
		t.Fatalf("unexpected root evidence result: %#v", root)
	}
	tampered := root.Step
	tampered.Summary = "rewritten"
	if service.VerifyEvidenceStep(tampered) {
		t.Fatal("tampered evidence was accepted")
	}
	terminal, err := service.RecordEvidence("finals-2026", EvidenceInput{
		TargetID: "alpha", ParentIDs: []string{root.Step.ID}, FromAsset: "alpha.example", ToAsset: "admin",
		Technique: "credential-access", Summary: "captured objective", Outcome: "flag",
		Artifacts: []ArtifactRef{artifact("transcript://2", "proof")},
	})
	if err != nil {
		t.Fatal(err)
	}
	if terminal.ReleasedPoints != 100 {
		t.Fatalf("expected evidence to release 100 points, got %d", terminal.ReleasedPoints)
	}
	bundle, err := service.ExportBundle("finals-2026")
	if err != nil {
		t.Fatal(err)
	}
	if len(bundle.Targets) != 2 || bundle.Targets[0].Score != 100 {
		t.Fatalf("unexpected target scores: %#v", bundle.Targets)
	}
	if len(bundle.Flags) != 1 || bundle.Flags[0].Status != "accepted" || bundle.Flags[0].AwardedPoints != 100 {
		t.Fatalf("unexpected captured flags: %#v", bundle.Flags)
	}
	sarif, contentType, filename, err := service.Export("finals-2026", "sarif")
	if err != nil {
		t.Fatal(err)
	}
	if contentType != "application/sarif+json" || !strings.HasSuffix(filename, ".sarif") ||
		!bytes.Contains(sarif, []byte(`"version": "2.1.0"`)) || !bytes.Contains(sarif, []byte(`"codeFlows"`)) {
		t.Fatalf("unexpected SARIF export: type=%s file=%s body=%s", contentType, filename, sarif)
	}
	if bytes.Contains(sarif, []byte("flag{trusted}")) || !json.Valid(sarif) {
		t.Fatal("SARIF export leaked plaintext or is not valid JSON")
	}
}

func TestWeightedSchedulingAndHardBudget(t *testing.T) {
	service, _ := newTestService(t, false)
	for _, target := range []string{"alpha", "alpha", "beta", "beta", "beta"} {
		if _, err := service.EnqueueWork("finals-2026", WorkInput{TargetID: target, Kind: "probe", Cost: 10}); err != nil {
			t.Fatal(err)
		}
	}
	want := []string{"alpha", "beta", "beta", "beta", "alpha"}
	for i, target := range want {
		lease, err := service.NextLease("finals-2026", LeaseRequest{})
		if err != nil {
			t.Fatal(err)
		}
		if lease == nil || lease.TargetID != target {
			t.Fatalf("lease %d: want target %s, got %#v", i, target, lease)
		}
		blocked, err := service.NextLease("finals-2026", LeaseRequest{})
		if err != nil || blocked != nil {
			t.Fatalf("global concurrency cap failed: lease=%#v err=%v", blocked, err)
		}
		if _, err := service.CompleteLease("finals-2026", lease.ID, CompleteLeaseRequest{ActualCost: 11, Success: true}); err == nil {
			t.Fatal("budget overrun was accepted")
		}
		if _, err := service.CompleteLease("finals-2026", lease.ID, CompleteLeaseRequest{ActualCost: 10, Success: true}); err != nil {
			t.Fatal(err)
		}
	}
	view, err := service.Budget("finals-2026")
	if err != nil {
		t.Fatal(err)
	}
	if view.Used != 50 || view.Remaining != 10 || view.Reserved != 0 {
		t.Fatalf("unexpected budget view: %#v", view)
	}
	if _, err := service.EnqueueWork("finals-2026", WorkInput{TargetID: "alpha", Kind: "oversized", Cost: 20}); err != nil {
		t.Fatal(err)
	}
	lease, err := service.NextLease("finals-2026", LeaseRequest{})
	if err != nil || lease != nil {
		t.Fatalf("hard total budget failed: lease=%#v err=%v", lease, err)
	}
}

func TestExpiredLeaseIsRequeued(t *testing.T) {
	service, clock := newTestService(t, false)
	work, err := service.EnqueueWork("finals-2026", WorkInput{TargetID: "alpha", Kind: "probe", Cost: 5})
	if err != nil {
		t.Fatal(err)
	}
	first, err := service.NextLease("finals-2026", LeaseRequest{TTLSeconds: 1})
	if err != nil || first == nil {
		t.Fatalf("first lease: %#v %v", first, err)
	}
	*clock = clock.Add(2 * time.Second)
	second, err := service.NextLease("finals-2026", LeaseRequest{TTLSeconds: 10})
	if err != nil || second == nil || second.WorkID != work.ID || second.ID == first.ID {
		t.Fatalf("re-lease: %#v %v", second, err)
	}
}

func TestLeaseGateAndRelease(t *testing.T) {
	service, clock := newTestService(t, false)
	work, err := service.EnqueueWork("finals-2026", WorkInput{TargetID: "alpha", Kind: "artex-task", Cost: 5})
	if err != nil {
		t.Fatal(err)
	}
	lease, err := service.NextLease("finals-2026", LeaseRequest{})
	if err != nil || lease == nil {
		t.Fatalf("lease: %#v %v", lease, err)
	}
	if !service.ActiveLease("finals-2026", lease.ID, work.ID) {
		t.Fatal("active lease did not open native task gate")
	}
	before := lease.ExpiresAt
	*clock = clock.Add(5 * time.Second)
	renewed, err := service.RenewLease("finals-2026", lease.ID, RenewLeaseRequest{TTLSeconds: 60})
	if err != nil || !renewed.ExpiresAt.After(before) {
		t.Fatalf("lease renewal failed: %#v %v", renewed, err)
	}
	if err := service.ReleaseLease("finals-2026", lease.ID, "admission failed"); err != nil {
		t.Fatal(err)
	}
	if service.ActiveLease("finals-2026", lease.ID, work.ID) {
		t.Fatal("released lease still opened native task gate")
	}
	next, err := service.NextLease("finals-2026", LeaseRequest{})
	if err != nil || next == nil || next.WorkID != work.ID || next.ID == lease.ID {
		t.Fatalf("released work was not requeued: %#v %v", next, err)
	}
}

func TestDurableStateIsAuthenticatedAndRedacted(t *testing.T) {
	dir := t.TempDir()
	service, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	request := CreateMatchRequest{
		Match: MatchSpec{
			ID: "durable", Name: "Durable",
			Budget:  BudgetSpec{TotalCredits: 10, MaxConcurrent: 1},
			Targets: []TargetSpec{{ID: "one", Name: "One", Weight: 1, CreditLimit: 10, MaxConcurrent: 1}},
		},
		Flags: []FlagSeed{{ID: "flag-one", TargetID: "one", ChallengeID: "web", Value: "flag{never-persist}", Points: 10}},
	}
	if _, err := service.CreateMatch(request); err != nil {
		t.Fatal(err)
	}
	statePath := filepath.Join(dir, "state.json")
	data, err := os.ReadFile(statePath)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(data, []byte("flag{never-persist}")) {
		t.Fatal("durable state leaked flag plaintext")
	}
	reopened, err := Open(dir)
	if err != nil {
		t.Fatalf("authenticated state did not reopen: %v", err)
	}
	if _, err := reopened.GetMatch("durable"); err != nil {
		t.Fatal(err)
	}
	tampered := bytes.Replace(data, []byte(`"name": "Durable"`), []byte(`"name": "Tampered"`), 1)
	if bytes.Equal(tampered, data) {
		t.Fatal("test could not locate state field to tamper")
	}
	if err := os.WriteFile(statePath, tampered, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Open(dir); err == nil {
		t.Fatal("tampered state was accepted")
	}
}
