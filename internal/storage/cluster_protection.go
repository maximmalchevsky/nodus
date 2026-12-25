package storage

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"
)

// ClusterProtection holds local per-connection environment label and write-protection flag.
type ClusterProtection struct {
	Environment string `json:"environment"`
	Protected   bool   `json:"protected"`
}

func ValidClusterEnvironment(env string) bool {
	switch env {
	case "", "development", "staging", "production":
		return true
	default:
		return false
	}
}

// GetClusterProtection returns the saved protection settings for clusterID,
// defaulting to {Environment: "", Protected: false} when no override row exists.
// Database errors are returned so callers can fail closed.
func (s *Store) GetClusterProtection(ctx context.Context, clusterID string) (ClusterProtection, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.db == nil {
		return ClusterProtection{}, errors.New("storage is closed")
	}
	var env string
	var prot int64
	err := s.db.QueryRowContext(
		ctx,
		`SELECT environment, protected FROM cluster_protection WHERE cluster_id = ?`,
		clusterID,
	).Scan(&env, &prot)
	if errors.Is(err, sql.ErrNoRows) {
		return ClusterProtection{Environment: "", Protected: false}, nil
	}
	if err != nil {
		return ClusterProtection{}, fmt.Errorf("read cluster protection: %w", err)
	}
	if !ValidClusterEnvironment(env) || (prot != 0 && prot != 1) {
		return ClusterProtection{}, errors.New("invalid cluster protection record")
	}
	return ClusterProtection{
		Environment: env,
		Protected:   prot != 0,
	}, nil
}

// SetClusterProtection upserts environment and protection settings for an existing cluster.
func (s *Store) SetClusterProtection(ctx context.Context, clusterID string, p ClusterProtection) error {
	if !ValidClusterEnvironment(p.Environment) {
		return fmt.Errorf("invalid cluster environment %q", p.Environment)
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.db == nil {
		return errors.New("storage is closed")
	}
	protInt := int64(0)
	if p.Protected {
		protInt = 1
	}
	now := time.Now().UTC().Format(time.RFC3339)
	_, err := s.db.ExecContext(
		ctx,
		`INSERT INTO cluster_protection (cluster_id, environment, protected, updated_at)
		 VALUES (?, ?, ?, ?)
		 ON CONFLICT(cluster_id) DO UPDATE SET
		   environment = excluded.environment,
		   protected = excluded.protected,
		   updated_at = excluded.updated_at`,
		clusterID,
		p.Environment,
		protInt,
		now,
	)
	if err != nil {
		return fmt.Errorf("save cluster protection: %w", err)
	}
	return nil
}
