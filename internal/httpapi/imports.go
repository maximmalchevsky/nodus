package httpapi

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"

	clientcmdapi "k8s.io/client-go/tools/clientcmd/api"
	"nodus/internal/kube"
)

const (
	ImportSessionTTL = 15 * time.Minute
)

type ConfiguredMount struct {
	ID         string
	Label      string
	Dir        string
	ConfigName string // default "config" or "kubeconfig"
}

type ImportPreview struct {
	ID        string                `json:"id"`
	ExpiresAt string                `json:"expiresAt"`
	Contexts  []kube.ContextSummary `json:"contexts"`
}

type ephemeralImport struct {
	id        string
	expiresAt time.Time
	config    *clientcmdapi.Config
	contexts  []kube.ContextSummary
	source    kube.SourceType
	mountRoot *os.Root
}

type ImportManager struct {
	mu        sync.RWMutex
	sessions  map[string]*ephemeralImport
	stopPrune chan struct{}
}

func NewImportManager() *ImportManager {
	im := &ImportManager{
		sessions:  make(map[string]*ephemeralImport),
		stopPrune: make(chan struct{}),
	}
	go im.pruneLoop()
	return im
}

func (im *ImportManager) Close() {
	select {
	case <-im.stopPrune:
	default:
		close(im.stopPrune)
	}

	im.mu.Lock()
	defer im.mu.Unlock()
	for _, s := range im.sessions {
		if s.mountRoot != nil {
			_ = s.mountRoot.Close()
		}
	}
	im.sessions = make(map[string]*ephemeralImport)
}

func (im *ImportManager) generateID() string {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

func (im *ImportManager) CreateUploadImport(data []byte) (*ImportPreview, error) {
	parsed, err := kube.ParseAndValidate(data, kube.SourceUpload, nil)
	if err != nil {
		return nil, err
	}

	id := im.generateID()
	expiresAt := time.Now().Add(ImportSessionTTL)

	item := &ephemeralImport{
		id:        id,
		expiresAt: expiresAt,
		config:    parsed.Config,
		contexts:  parsed.Contexts,
		source:    kube.SourceUpload,
		mountRoot: nil,
	}

	im.mu.Lock()
	im.sessions[id] = item
	im.mu.Unlock()

	return &ImportPreview{
		ID:        id,
		ExpiresAt: expiresAt.UTC().Format(time.RFC3339),
		Contexts:  parsed.Contexts,
	}, nil
}

func (im *ImportManager) CreateMountImport(mount ConfiguredMount) (*ImportPreview, error) {
	if mount.Dir == "" {
		return nil, errors.New("mount directory is not configured")
	}

	root, err := os.OpenRoot(mount.Dir)
	if err != nil {
		return nil, fmt.Errorf("open mount root %s: %w", mount.Dir, err)
	}

	cfgName := mount.ConfigName
	if cfgName == "" {
		cfgName = "config"
	}

	// Bounded regular-file read
	data, err := kube.SafeReadMountFile(root, cfgName, kube.MaxKubeconfigSize)
	if err != nil {
		// try kubeconfig
		if altData, altErr := kube.SafeReadMountFile(root, "kubeconfig", kube.MaxKubeconfigSize); altErr == nil {
			data = altData
		} else {
			_ = root.Close()
			return nil, fmt.Errorf("read kubeconfig from mount root: %w", err)
		}
	}

	parsed, err := kube.ParseAndValidate(data, kube.SourceMount, root)
	if err != nil {
		_ = root.Close()
		return nil, err
	}

	id := im.generateID()
	expiresAt := time.Now().Add(ImportSessionTTL)

	item := &ephemeralImport{
		id:        id,
		expiresAt: expiresAt,
		config:    parsed.Config,
		contexts:  parsed.Contexts,
		source:    kube.SourceMount,
		mountRoot: root,
	}

	im.mu.Lock()
	im.sessions[id] = item
	im.mu.Unlock()

	return &ImportPreview{
		ID:        id,
		ExpiresAt: expiresAt.UTC().Format(time.RFC3339),
		Contexts:  parsed.Contexts,
	}, nil
}

type CommitResult struct {
	ContextName    string
	Server         string
	Source         string
	InsecureTLS    bool
	KubeconfigData []byte
}

func (im *ImportManager) Commit(id, contextName string, confirmInsecureTLS bool) (*CommitResult, error) {
	im.mu.RLock()
	session, ok := im.sessions[id]
	if !ok || time.Now().After(session.expiresAt) {
		im.mu.RUnlock()
		return nil, errors.New("IMPORT_EXPIRED")
	}
	im.mu.RUnlock()

	// Build snapshot BEFORE deleting ephemeral session.
	// If validation fails or TLS confirmation is required, the session is preserved!
	snapshotYAML, err := kube.BuildSnapshot(session.config, contextName, session.source, session.mountRoot, confirmInsecureTLS)
	if err != nil {
		return nil, err
	}

	// Now delete from ephemeral sessions upon success
	im.mu.Lock()
	delete(im.sessions, id)
	im.mu.Unlock()

	defer func() {
		if session.mountRoot != nil {
			_ = session.mountRoot.Close()
		}
	}()

	// Extract server & insecureTLS
	ctxObj := session.config.Contexts[contextName]
	clusterObj := session.config.Clusters[ctxObj.Cluster]

	return &CommitResult{
		ContextName:    contextName,
		Server:         clusterObj.Server,
		Source:         string(session.source),
		InsecureTLS:    clusterObj.InsecureSkipTLSVerify,
		KubeconfigData: snapshotYAML,
	}, nil
}

func (im *ImportManager) pruneLoop() {
	ticker := time.NewTicker(2 * time.Minute)
	defer ticker.Stop()
	for {
		select {
		case <-im.stopPrune:
			return
		case <-ticker.C:
			im.prune()
		}
	}
}

func (im *ImportManager) prune() {
	im.mu.Lock()
	defer im.mu.Unlock()
	now := time.Now()
	for id, s := range im.sessions {
		if now.After(s.expiresAt) {
			if s.mountRoot != nil {
				_ = s.mountRoot.Close()
			}
			delete(im.sessions, id)
		}
	}
}

// DiscoverMounts discovers subdirectories or files in mountsDir.
func DiscoverMounts(mountsDir string) []ConfiguredMount {
	if mountsDir == "" {
		return nil
	}
	entries, err := os.ReadDir(mountsDir)
	if err != nil {
		return nil
	}

	var result []ConfiguredMount
	for _, entry := range entries {
		path := filepath.Join(mountsDir, entry.Name())
		if entry.IsDir() {
			result = append(result, ConfiguredMount{
				ID:         entry.Name(),
				Label:      fmt.Sprintf("Mount: %s", entry.Name()),
				Dir:        path,
				ConfigName: "config",
			})
		} else if entry.Name() == "config" || entry.Name() == "kubeconfig" || filepath.Ext(entry.Name()) == ".yaml" || filepath.Ext(entry.Name()) == ".yml" {
			// Single file in mounts dir: use parent dir as root
			id := entry.Name()
			result = append(result, ConfiguredMount{
				ID:         id,
				Label:      fmt.Sprintf("Mount: %s", entry.Name()),
				Dir:        mountsDir,
				ConfigName: entry.Name(),
			})
		}
	}
	return result
}
