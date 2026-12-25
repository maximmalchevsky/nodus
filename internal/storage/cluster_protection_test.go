package storage

import (
	"path/filepath"
	"testing"
)

func TestClusterProtectionPersistenceDefaultsAndCascade(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "nodus.db")
	s, err := Open(t.Context(), dbPath)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Queries().InsertCluster(t.Context(), InsertClusterParams{
		ID: "c1", DisplayName: "Prod", ContextName: "prod", ServerUrl: "http://127.0.0.1:1",
		Source: "test", InsecureTls: 0, CredentialsPath: "", CreatedAt: "2026-12-22T00:00:00Z", UpdatedAt: "2026-12-22T00:00:00Z",
	}); err != nil {
		t.Fatal(err)
	}

	// Default when no row exists.
	got, err := s.GetClusterProtection(t.Context(), "c1")
	if err != nil {
		t.Fatal(err)
	}
	if got.Environment != "" || got.Protected {
		t.Fatalf("expected default empty/false, got %+v", got)
	}

	// Invalid environment rejected.
	if err := s.SetClusterProtection(t.Context(), "c1", ClusterProtection{Environment: "prod", Protected: true}); err == nil {
		t.Fatal("expected error for invalid environment")
	}

	// Save and verify persistence across reopen.
	want := ClusterProtection{Environment: "production", Protected: true}
	if err := s.SetClusterProtection(t.Context(), "c1", want); err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}

	s2, err := Open(t.Context(), dbPath)
	if err != nil {
		t.Fatal(err)
	}
	got2, err := s2.GetClusterProtection(t.Context(), "c1")
	if err != nil {
		t.Fatal(err)
	}
	if got2 != want {
		t.Fatalf("persisted protection = %+v, want %+v", got2, want)
	}

	// Deleting cluster cascades protection row deletion.
	if err := s2.Queries().DeleteCluster(t.Context(), "c1"); err != nil {
		t.Fatal(err)
	}
	var count int
	if err := s2.DB().QueryRowContext(t.Context(), `SELECT COUNT(1) FROM cluster_protection WHERE cluster_id = 'c1'`).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 0 {
		t.Fatalf("expected cascaded delete of protection row, got count=%d", count)
	}

	// Closed store fails with error so callers fail closed.
	_ = s2.Close()
	if _, err := s2.GetClusterProtection(t.Context(), "c1"); err == nil {
		t.Fatal("expected error on closed store")
	}
}
