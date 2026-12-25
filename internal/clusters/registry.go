package clusters

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"nodus/internal/kube"
)

type ClusterSummary struct {
	ID          string `json:"id"`
	DisplayName string `json:"displayName"`
	Context     string `json:"context"`
	Server      string `json:"server"`
	Source      string `json:"source"`
	InsecureTLS bool   `json:"insecureTLS"`
	Version     string `json:"version,omitempty"`
	Status      string `json:"status"` // unknown | connected | unreachable | tls-error | unauthorized
}

type ClusterInstance struct {
	ID           string
	Summary      ClusterSummary
	Client       *kube.K8sClient
	Generation   uint64
	cancelCtx    context.Context
	cancelFunc   context.CancelFunc
	statusCache  string
	versionCache string
	statusTime   time.Time
	mu           sync.RWMutex
}

func (ci *ClusterInstance) Context() context.Context {
	return ci.cancelCtx
}

func (ci *ClusterInstance) GetStatus(ctx context.Context) (string, string) {
	ci.mu.Lock()
	defer ci.mu.Unlock()

	if ci.statusCache != "" && time.Since(ci.statusTime) < 5*time.Second {
		return ci.statusCache, ci.versionCache
	}

	status, version := ci.Client.CheckStatus(ctx)
	ci.versionCache = version
	ci.statusCache = status
	ci.statusTime = time.Now()
	return status, version
}

type Registry struct {
	mu        sync.RWMutex
	instances map[string]*ClusterInstance
	vault     *kube.Vault
}

func NewRegistry(vault *kube.Vault) *Registry {
	return &Registry{
		instances: make(map[string]*ClusterInstance),
		vault:     vault,
	}
}

func (r *Registry) Register(id, displayName, contextName, server, source string, insecureTLS bool, kubeconfigData []byte) (*ClusterInstance, error) {
	r.mu.Lock()
	defer r.mu.Unlock()

	// If already registered, cancel previous instance streams
	if prev, ok := r.instances[id]; ok {
		prev.cancelFunc()
	}

	client, err := kube.NewK8sClient(kubeconfigData)
	if err != nil {
		return nil, fmt.Errorf("init k8s client for %s: %w", id, err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	gen := uint64(1)
	if prev, ok := r.instances[id]; ok {
		gen = prev.Generation + 1
	}

	instance := &ClusterInstance{
		ID: id,
		Summary: ClusterSummary{
			ID:          id,
			DisplayName: displayName,
			Context:     contextName,
			Server:      server,
			Source:      source,
			InsecureTLS: insecureTLS,
			Status:      "unknown",
		},
		Client:      client,
		Generation:  gen,
		cancelCtx:   ctx,
		cancelFunc:  cancel,
		statusCache: "unknown",
		statusTime:  time.Time{},
	}

	r.instances[id] = instance
	return instance, nil
}

func (r *Registry) Get(id string) (*ClusterInstance, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	inst, ok := r.instances[id]
	return inst, ok
}

func (r *Registry) Unregister(id string) {
	r.mu.Lock()
	defer r.mu.Unlock()

	if inst, ok := r.instances[id]; ok {
		inst.cancelFunc()
		delete(r.instances, id)
	}
}

func (r *Registry) ListSummaries(ctx context.Context) []ClusterSummary {
	r.mu.RLock()
	defer r.mu.RUnlock()

	summaries := make([]ClusterSummary, 0, len(r.instances))
	for _, inst := range r.instances {
		s := inst.Summary
		// Use cached status or unknown
		inst.mu.RLock()
		if inst.statusCache != "" {
			s.Status = inst.statusCache
			s.Version = inst.versionCache
		}
		inst.mu.RUnlock()
		summaries = append(summaries, s)
	}
	return summaries
}

func (r *Registry) Close() {
	r.mu.Lock()
	defer r.mu.Unlock()

	for _, inst := range r.instances {
		inst.cancelFunc()
	}
	r.instances = make(map[string]*ClusterInstance)
}

var ErrClusterNotFound = errors.New("cluster not found")
