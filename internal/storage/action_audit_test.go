package storage

import (
	"fmt"
	"path/filepath"
	"testing"
)

func insertTestCluster(t *testing.T, s *Store, id string) {
	t.Helper()
	if _, err := s.Queries().InsertCluster(t.Context(), InsertClusterParams{
		ID: id, DisplayName: id, ContextName: id, ServerUrl: "http://127.0.0.1:1",
		Source: "test", InsecureTls: 0, CredentialsPath: "",
		CreatedAt: "2026-12-23T00:00:00Z", UpdatedAt: "2026-12-23T00:00:00Z",
	}); err != nil {
		t.Fatal(err)
	}
}

func TestActionAuditPersistenceIsolationRetentionAndCascade(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "nodus.db")
	s, err := Open(t.Context(), dbPath)
	if err != nil {
		t.Fatal(err)
	}
	insertTestCluster(t, s, "c1")
	insertTestCluster(t, s, "c2")

	// Empty list is non-nil slice.
	empty, err := s.ListActionAudit(t.Context(), "c1", 0)
	if err != nil {
		t.Fatal(err)
	}
	if empty == nil || len(empty) != 0 {
		t.Fatalf("expected empty non-nil slice, got %#v", empty)
	}

	// Strict validation rejects arbitrary action strings, invalid outcomes, status, and malformed fields.
	badEntries := []ActionAuditEntry{
		{Timestamp: 1, Action: "arbitrary-secret-token", Resource: "pods", Namespace: "default", Name: "web", Outcome: AuditOutcomeAccepted, Status: 200},
		{Timestamp: 1, Action: "scale", Resource: "BAD/RES", Namespace: "default", Name: "web", Outcome: AuditOutcomeAccepted, Status: 200},
		{Timestamp: 1, Action: "scale", Resource: "deployments", Namespace: "default/extra", Name: "web", Outcome: AuditOutcomeAccepted, Status: 200},
		{Timestamp: 1, Action: "scale", Resource: "deployments", Namespace: "default", Name: "web\nsecret", Outcome: AuditOutcomeAccepted, Status: 200},
		{Timestamp: 1, Action: "scale", Resource: "deployments", Namespace: "default", Name: "web", Outcome: "ok", Status: 200},
		{Timestamp: 1, Action: "scale", Resource: "deployments", Namespace: "default", Name: "web", Outcome: AuditOutcomeFailed, Status: 700},
	}
	for i, bad := range badEntries {
		if err := s.RecordActionAudit(t.Context(), "c1", bad); err == nil {
			t.Fatalf("case %d: expected validation error for %+v", i, bad)
		}
	}

	// Record an entry for c2 to verify isolation during c1 pruning.
	c2Entry := ActionAuditEntry{
		Timestamp: 1000, Action: "helm/upgrade", Resource: "helm", Namespace: "apps", Name: "gateway",
		Outcome: AuditOutcomeAccepted, Status: 200,
	}
	if err := s.RecordActionAudit(t.Context(), "c2", c2Entry); err != nil {
		t.Fatal(err)
	}

	// Insert 520 entries into c1 (same timestamp tests tie-breaking by id DESC).
	const total = ActionAuditLimitPerCluster + 20
	for i := 1; i <= total; i++ {
		ts := int64(2000)
		if i > 10 {
			ts = int64(2000 + i)
		}
		if err := s.RecordActionAudit(t.Context(), "c1", ActionAuditEntry{
			Timestamp: ts,
			Action:    "scale",
			Resource:  "deployments",
			Namespace: "apps",
			Name:      fmt.Sprintf("svc-%d", i),
			Outcome:   AuditOutcomeAccepted,
			Status:    200,
		}); err != nil {
			t.Fatalf("insert %d: %v", i, err)
		}
	}

	// Persist across reopen.
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	s2, err := Open(t.Context(), dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer s2.Close()

	// Verify c1 is bounded to 500 newest entries, newest first.
	c1Items, err := s2.ListActionAudit(t.Context(), "c1", 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(c1Items) != ActionAuditLimitPerCluster {
		t.Fatalf("expected %d rows for c1, got %d", ActionAuditLimitPerCluster, len(c1Items))
	}
	if c1Items[0].Name != fmt.Sprintf("svc-%d", total) {
		t.Fatalf("expected newest entry svc-%d first, got %s", total, c1Items[0].Name)
	}
	if c1Items[len(c1Items)-1].Name != "svc-21" {
		t.Fatalf("expected oldest retained entry svc-21 last, got %s", c1Items[len(c1Items)-1].Name)
	}

	// Verify c2 was untouched.
	c2Items, err := s2.ListActionAudit(t.Context(), "c2", 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(c2Items) != 1 || c2Items[0] != c2Entry {
		t.Fatalf("c2 isolation broken: got %+v", c2Items)
	}

	// Verify cluster deletion cascades audit rows for c1 only.
	if err := s2.Queries().DeleteCluster(t.Context(), "c1"); err != nil {
		t.Fatal(err)
	}
	var c1Count, c2Count int
	if err := s2.DB().QueryRowContext(t.Context(), `SELECT COUNT(1) FROM action_audit WHERE cluster_id = 'c1'`).Scan(&c1Count); err != nil {
		t.Fatal(err)
	}
	if err := s2.DB().QueryRowContext(t.Context(), `SELECT COUNT(1) FROM action_audit WHERE cluster_id = 'c2'`).Scan(&c2Count); err != nil {
		t.Fatal(err)
	}
	if c1Count != 0 || c2Count != 1 {
		t.Fatalf("expected c1=0, c2=1 after delete, got c1=%d c2=%d", c1Count, c2Count)
	}
}

func TestActionAuditSchemaMigrationAndNoRegression(t *testing.T) {
	s, err := Open(t.Context(), ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()

	var versions int
	if err := s.DB().QueryRowContext(t.Context(), `SELECT COUNT(1) FROM schema_migrations WHERE version IN (1, 2, 3)`).Scan(&versions); err != nil {
		t.Fatal(err)
	}
	if versions != 3 {
		t.Fatalf("expected migrations 1,2,3 applied, got %d", versions)
	}

	insertTestCluster(t, s, "c1")
	if err := s.SetClusterProtection(t.Context(), "c1", ClusterProtection{Environment: "staging", Protected: true}); err != nil {
		t.Fatal(err)
	}
	if err := s.RecordActionAudit(t.Context(), "c1", ActionAuditEntry{
		Timestamp: 12345, Action: "helm/install", Resource: "helm", Namespace: "_cluster", Name: "release-1",
		Outcome: AuditOutcomeUnknown, Status: 502,
	}); err != nil {
		t.Fatal(err)
	}
	prot, err := s.GetClusterProtection(t.Context(), "c1")
	if err != nil || !prot.Protected || prot.Environment != "staging" {
		t.Fatalf("protection regression: %+v err=%v", prot, err)
	}
}
