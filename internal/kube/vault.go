package kube

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// Vault manages sensitive kubeconfig snapshot files with strict permissions (0700 dir, 0600 files).
type Vault struct {
	dir string
}

func NewVault(dir string) (*Vault, error) {
	cleanDir := filepath.Clean(dir)
	if err := os.MkdirAll(cleanDir, 0700); err != nil {
		return nil, fmt.Errorf("create vault dir %s: %w", cleanDir, err)
	}
	// Enforce 0700 on existing directory
	if err := os.Chmod(cleanDir, 0700); err != nil {
		return nil, fmt.Errorf("chmod vault dir %s: %w", cleanDir, err)
	}
	return &Vault{dir: cleanDir}, nil
}

// Dir returns the vault base directory.
func (v *Vault) Dir() string {
	return v.dir
}

func (v *Vault) resolvePath(clusterID string) (string, error) {
	if !validClusterIDRegex.MatchString(clusterID) {
		return "", fmt.Errorf("invalid cluster ID %q: must be alphanumeric/dash/underscore (1-64 chars)", clusterID)
	}
	finalPath := filepath.Join(v.dir, clusterID+".yaml")
	cleanFinal := filepath.Clean(finalPath)

	// Ensure path stays strictly inside vault directory
	if !strings.HasPrefix(cleanFinal, v.dir+string(filepath.Separator)) {
		return "", errors.New("vault path traversal rejected")
	}
	return cleanFinal, nil
}

// SaveCredentials writes data to a temporary file, sets 0600 permissions, syncs, and atomically renames.
func (v *Vault) SaveCredentials(clusterID string, data []byte) (string, error) {
	finalPath, err := v.resolvePath(clusterID)
	if err != nil {
		return "", err
	}
	tmpPath := finalPath + ".tmp"

	// Create/overwrite tmp file with 0600
	f, err := os.OpenFile(tmpPath, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0600)
	if err != nil {
		return "", fmt.Errorf("open tmp credential file: %w", err)
	}

	if _, err := f.Write(data); err != nil {
		_ = f.Close()
		_ = os.Remove(tmpPath)
		return "", fmt.Errorf("write tmp credential file: %w", err)
	}

	if err := f.Sync(); err != nil {
		_ = f.Close()
		_ = os.Remove(tmpPath)
		return "", fmt.Errorf("sync tmp credential file: %w", err)
	}

	if err := f.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return "", fmt.Errorf("close tmp credential file: %w", err)
	}

	if err := os.Chmod(tmpPath, 0600); err != nil {
		_ = os.Remove(tmpPath)
		return "", fmt.Errorf("chmod tmp credential file: %w", err)
	}

	if err := os.Rename(tmpPath, finalPath); err != nil {
		_ = os.Remove(tmpPath)
		return "", fmt.Errorf("atomic rename credential file: %w", err)
	}

	return finalPath, nil
}

// DeleteCredentials removes the cluster credentials file from the vault.
func (v *Vault) DeleteCredentials(clusterID string) error {
	path, err := v.resolvePath(clusterID)
	if err != nil {
		return err
	}
	if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
		return fmt.Errorf("remove credential file %s: %w", path, err)
	}
	return nil
}

// ReadCredentials reads the cluster credentials file from the vault.
func (v *Vault) ReadCredentials(clusterID string) ([]byte, error) {
	path, err := v.resolvePath(clusterID)
	if err != nil {
		return nil, err
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read credential file %s: %w", path, err)
	}
	return data, nil
}
