package storage

import (
	"context"
	"testing"
	"time"
)

func TestStoreMigrationsAndCRUD(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	s, err := Open(ctx, ":memory:")
	if err != nil {
		t.Fatalf("Open failed: %v", err)
	}
	defer s.Close()

	// Verify default settings
	st, err := s.Queries().GetSettings(ctx)
	if err != nil {
		t.Fatalf("GetSettings failed: %v", err)
	}
	if st.Theme != "system" || st.Density != "comfortable" {
		t.Errorf("Unexpected default settings: %+v", st)
	}

	// Update settings
	updated, err := s.Queries().UpdateSettings(ctx, UpdateSettingsParams{
		Theme:     "dark",
		Density:   "compact",
		UpdatedAt: time.Now().UTC().Format(time.RFC3339),
	})
	if err != nil {
		t.Fatalf("UpdateSettings failed: %v", err)
	}
	if updated.Theme != "dark" || updated.Density != "compact" {
		t.Errorf("Unexpected updated settings: %+v", updated)
	}

	// Insert cluster
	now := time.Now().UTC().Format(time.RFC3339)
	cl, err := s.Queries().InsertCluster(ctx, InsertClusterParams{
		ID:              "test-cl-1",
		DisplayName:     "Test Cluster",
		ContextName:     "ctx-default",
		ServerUrl:       "https://127.0.0.1:6443",
		Source:          "upload",
		InsecureTls:     0,
		CredentialsPath: "/tmp/creds/test-cl-1.yaml",
		CreatedAt:       now,
		UpdatedAt:       now,
	})
	if err != nil {
		t.Fatalf("InsertCluster failed: %v", err)
	}
	if cl.ID != "test-cl-1" {
		t.Errorf("Unexpected cluster ID: %s", cl.ID)
	}

	// List clusters
	list, err := s.Queries().ListClusters(ctx)
	if err != nil {
		t.Fatalf("ListClusters failed: %v", err)
	}
	if len(list) != 1 || list[0].ID != "test-cl-1" {
		t.Errorf("Unexpected cluster list: %+v", list)
	}

	// Get cluster
	fetched, err := s.Queries().GetCluster(ctx, "test-cl-1")
	if err != nil {
		t.Fatalf("GetCluster failed: %v", err)
	}
	if fetched.DisplayName != "Test Cluster" {
		t.Errorf("Unexpected display name: %s", fetched.DisplayName)
	}

	// Delete cluster
	if err := s.Queries().DeleteCluster(ctx, "test-cl-1"); err != nil {
		t.Fatalf("DeleteCluster failed: %v", err)
	}

	listAfter, err := s.Queries().ListClusters(ctx)
	if err != nil {
		t.Fatalf("ListClusters after delete failed: %v", err)
	}
	if len(listAfter) != 0 {
		t.Errorf("Expected 0 clusters, got %d", len(listAfter))
	}
}
