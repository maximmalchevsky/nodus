package storage

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"time"
)

const (
	ActionAuditLimitPerCluster = 500

	AuditOutcomeAccepted = "accepted"
	AuditOutcomeFailed   = "failed"
	AuditOutcomeUnknown  = "unknown"
)

var (
	auditDNSLabelRe     = regexp.MustCompile(`^[a-z0-9]([-a-z0-9]*[a-z0-9])?$`)
	auditDNSSubdomainRe = regexp.MustCompile(`^[a-z0-9]([-a-z0-9]*[a-z0-9])?(\.[a-z0-9]([-a-z0-9]*[a-z0-9])?)*$`)

	allowedAuditActions = map[string]struct{}{
		"create":            {},
		"edit":              {},
		"delete":            {},
		"scale":             {},
		"restart":           {},
		"workload/runJob":   {},
		"workload/rollback": {},
		"gitops/refresh":    {},
		"gitops/reconcile":  {},
		"gitops/suspend":    {},
		"gitops/resume":     {},
		"gitops/sync":       {},
		"custom/create":     {},
		"custom/edit":       {},
		"custom/delete":     {},
		"helm/install":      {},
		"helm/upgrade":      {},
		"helm/rollback":     {},
		"helm/uninstall":    {},
		"unknown":           {},
	}
)

// ActionAuditEntry holds minimal allowlisted metadata for one local action attempt.
type ActionAuditEntry struct {
	Timestamp int64  `json:"timestamp"`
	Action    string `json:"action"`
	Resource  string `json:"resource"`
	Namespace string `json:"namespace"`
	Name      string `json:"name"`
	Outcome   string `json:"outcome"`
	Status    int    `json:"status"`
}

func IsAllowedAuditAction(action string) bool {
	_, ok := allowedAuditActions[action]
	return ok
}

func IsValidAuditOutcome(outcome string) bool {
	switch outcome {
	case AuditOutcomeAccepted, AuditOutcomeFailed, AuditOutcomeUnknown:
		return true
	default:
		return false
	}
}

func IsValidAuditResource(resource string) bool {
	if resource == "" {
		return true
	}
	return len(resource) <= 63 && auditDNSLabelRe.MatchString(resource)
}

func IsValidAuditNamespace(namespace string) bool {
	if namespace == "" || namespace == "_cluster" {
		return true
	}
	return len(namespace) <= 63 && auditDNSLabelRe.MatchString(namespace)
}

func IsValidAuditName(name string) bool {
	if name == "" {
		return true
	}
	return len(name) <= 253 && auditDNSSubdomainRe.MatchString(name)
}

func validateClusterID(clusterID string) bool {
	if clusterID == "" || len(clusterID) > 128 {
		return false
	}
	for _, r := range clusterID {
		if r < 0x21 || r == 0x7f || r == '/' || r == '\\' {
			return false
		}
	}
	return true
}

func validateActionAuditRecord(clusterID string, entry ActionAuditEntry) error {
	if !validateClusterID(clusterID) {
		return errors.New("invalid cluster id")
	}
	if !IsAllowedAuditAction(entry.Action) {
		return errors.New("invalid audit action")
	}
	if !IsValidAuditResource(entry.Resource) {
		return errors.New("invalid audit resource")
	}
	if !IsValidAuditNamespace(entry.Namespace) {
		return errors.New("invalid audit namespace")
	}
	if !IsValidAuditName(entry.Name) {
		return errors.New("invalid audit name")
	}
	if !IsValidAuditOutcome(entry.Outcome) {
		return errors.New("invalid audit outcome")
	}
	if entry.Status < 0 || entry.Status > 599 {
		return errors.New("invalid audit status")
	}
	return nil
}

// RecordActionAudit inserts one validated audit row for clusterID and keeps at most
// ActionAuditLimitPerCluster newest entries for that cluster.
func (s *Store) RecordActionAudit(ctx context.Context, clusterID string, entry ActionAuditEntry) error {
	if err := validateActionAuditRecord(clusterID, entry); err != nil {
		return err
	}
	if entry.Timestamp <= 0 {
		entry.Timestamp = time.Now().UTC().UnixMilli()
	}

	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.db == nil {
		return errors.New("storage is closed")
	}

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin action audit tx: %w", err)
	}

	if _, err := tx.ExecContext(
		ctx,
		`INSERT INTO action_audit (cluster_id, timestamp_ms, action, resource, namespace, name, outcome, status)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
		clusterID,
		entry.Timestamp,
		entry.Action,
		entry.Resource,
		entry.Namespace,
		entry.Name,
		entry.Outcome,
		entry.Status,
	); err != nil {
		_ = tx.Rollback()
		return fmt.Errorf("insert action audit: %w", err)
	}

	if _, err := tx.ExecContext(
		ctx,
		`DELETE FROM action_audit
		 WHERE cluster_id = ?
		   AND id NOT IN (
		       SELECT id FROM action_audit
		       WHERE cluster_id = ?
		       ORDER BY timestamp_ms DESC, id DESC
		       LIMIT ?
		   )`,
		clusterID,
		clusterID,
		ActionAuditLimitPerCluster,
	); err != nil {
		_ = tx.Rollback()
		return fmt.Errorf("prune action audit: %w", err)
	}

	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit action audit: %w", err)
	}
	return nil
}

// ListActionAudit returns up to limit newest audit entries for clusterID (newest first).
func (s *Store) ListActionAudit(ctx context.Context, clusterID string, limit int) ([]ActionAuditEntry, error) {
	if !validateClusterID(clusterID) {
		return nil, errors.New("invalid cluster id")
	}
	if limit <= 0 || limit > ActionAuditLimitPerCluster {
		limit = ActionAuditLimitPerCluster
	}

	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.db == nil {
		return nil, errors.New("storage is closed")
	}

	rows, err := s.db.QueryContext(
		ctx,
		`SELECT timestamp_ms, action, resource, namespace, name, outcome, status
		 FROM action_audit
		 WHERE cluster_id = ?
		 ORDER BY timestamp_ms DESC, id DESC
		 LIMIT ?`,
		clusterID,
		limit,
	)
	if err != nil {
		return nil, fmt.Errorf("list action audit: %w", err)
	}
	defer rows.Close()

	items := make([]ActionAuditEntry, 0)
	for rows.Next() {
		var item ActionAuditEntry
		if err := rows.Scan(
			&item.Timestamp,
			&item.Action,
			&item.Resource,
			&item.Namespace,
			&item.Name,
			&item.Outcome,
			&item.Status,
		); err != nil {
			return nil, fmt.Errorf("scan action audit: %w", err)
		}
		items = append(items, item)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate action audit: %w", err)
	}
	return items, nil
}
