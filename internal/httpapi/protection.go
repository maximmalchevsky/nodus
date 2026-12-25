package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"

	"github.com/gofiber/fiber/v3"

	"nodus/internal/security"
	"nodus/internal/storage"
)

const ErrCodeClusterProtected security.ErrorCode = "CLUSTER_PROTECTED"

func clusterProtectedError() *security.APIError {
	return security.NewAPIErrorWithSource(http.StatusForbidden, ErrCodeClusterProtected, "Cluster is protected against changes", security.ErrorSourceNodus)
}

func isClusterProtectedErr(err error) bool {
	var apiErr *security.APIError
	return errors.As(err, &apiErr) && apiErr.Code == ErrCodeClusterProtected
}

// checkClusterWritable enforces server-side write/exec/port-forward protection.
// When Store is configured, any DB read error fails closed.
func (s *Server) checkClusterWritable(ctx context.Context, clusterID string) error {
	if s.cfg.Store == nil {
		return nil
	}
	prot, err := s.cfg.Store.GetClusterProtection(ctx, clusterID)
	if err != nil {
		return security.NewAPIError(http.StatusServiceUnavailable, security.ErrCodeInternal, "Unable to verify cluster protection status")
	}
	if prot.Protected {
		return clusterProtectedError()
	}
	return nil
}

func (s *Server) registerTerminal(clusterID string, cancel context.CancelFunc) *terminalHandle {
	h := &terminalHandle{cancel: cancel}
	s.terminalsMu.Lock()
	defer s.terminalsMu.Unlock()
	if s.activeTerminals == nil {
		s.activeTerminals = make(map[string]map[*terminalHandle]struct{})
	}
	if s.activeTerminals[clusterID] == nil {
		s.activeTerminals[clusterID] = make(map[*terminalHandle]struct{})
	}
	s.activeTerminals[clusterID][h] = struct{}{}
	return h
}

func (s *Server) unregisterTerminal(clusterID string, h *terminalHandle) {
	s.terminalsMu.Lock()
	defer s.terminalsMu.Unlock()
	if set := s.activeTerminals[clusterID]; set != nil {
		delete(set, h)
		if len(set) == 0 {
			delete(s.activeTerminals, clusterID)
		}
	}
}

func (s *Server) revokeTerminals(clusterID string) {
	s.terminalsMu.Lock()
	set := s.activeTerminals[clusterID]
	handles := make([]*terminalHandle, 0, len(set))
	for h := range set {
		handles = append(handles, h)
	}
	delete(s.activeTerminals, clusterID)
	s.terminalsMu.Unlock()
	for _, h := range handles {
		h.revoked.Store(true)
		h.cancel()
	}
}

func (s *Server) handleGetClusterProtection(c fiber.Ctx) error {
	c.Set("Cache-Control", "no-store")
	if s.cfg.Store == nil {
		return security.SendAPIError(c, security.NewAPIError(http.StatusServiceUnavailable, security.ErrCodeInternal, "Protection storage is unavailable"))
	}
	id := c.Params("id")
	ctx := c.Context()
	if _, err := s.cfg.Store.Queries().GetCluster(ctx, id); err != nil {
		return security.SendAPIError(c, security.NewAPIError(http.StatusNotFound, security.ErrCodeNotFound, "Cluster not found"))
	}
	prot, err := s.cfg.Store.GetClusterProtection(ctx, id)
	if err != nil {
		return security.SendAPIError(c, security.NewAPIError(http.StatusServiceUnavailable, security.ErrCodeInternal, "Failed to read cluster protection"))
	}
	return c.JSON(prot)
}

func decodeClusterProtection(body []byte) (storage.ClusterProtection, error) {
	dec := json.NewDecoder(bytes.NewReader(body))
	tok, err := dec.Token()
	if err != nil {
		return storage.ClusterProtection{}, err
	}
	delim, ok := tok.(json.Delim)
	if !ok || delim != '{' {
		return storage.ClusterProtection{}, errors.New("expected JSON object")
	}

	var out storage.ClusterProtection
	var seenEnv, seenProt bool
	for dec.More() {
		keyTok, err := dec.Token()
		if err != nil {
			return storage.ClusterProtection{}, err
		}
		key, ok := keyTok.(string)
		if !ok {
			return storage.ClusterProtection{}, errors.New("expected string key")
		}
		valTok, err := dec.Token()
		if err != nil {
			return storage.ClusterProtection{}, err
		}
		switch key {
		case "environment":
			if seenEnv {
				return storage.ClusterProtection{}, errors.New("duplicate environment field")
			}
			env, ok := valTok.(string)
			if !ok {
				return storage.ClusterProtection{}, errors.New("environment must be a string")
			}
			seenEnv = true
			out.Environment = env
		case "protected":
			if seenProt {
				return storage.ClusterProtection{}, errors.New("duplicate protected field")
			}
			prot, ok := valTok.(bool)
			if !ok {
				return storage.ClusterProtection{}, errors.New("protected must be a boolean")
			}
			seenProt = true
			out.Protected = prot
		default:
			return storage.ClusterProtection{}, errors.New("unknown field")
		}
	}

	endTok, err := dec.Token()
	if err != nil {
		return storage.ClusterProtection{}, err
	}
	if endDelim, ok := endTok.(json.Delim); !ok || endDelim != '}' {
		return storage.ClusterProtection{}, errors.New("expected closing brace")
	}
	if _, err := dec.Token(); err != io.EOF {
		return storage.ClusterProtection{}, errors.New("unexpected trailing tokens")
	}
	if !seenEnv || !seenProt {
		return storage.ClusterProtection{}, errors.New("environment and protected are required")
	}
	if !storage.ValidClusterEnvironment(out.Environment) {
		return storage.ClusterProtection{}, errors.New("invalid environment value")
	}
	return out, nil
}

func (s *Server) handlePutClusterProtection(c fiber.Ctx) error {
	c.Set("Cache-Control", "no-store")
	if !s.cfg.SecurityGuard.IsOriginAllowed(c.Get("Origin")) {
		return security.SendAPIError(c, security.NewAPIErrorWithSource(http.StatusForbidden, security.ErrCodeForbidden, "Allowed Origin required", security.ErrorSourceNodus))
	}
	if s.cfg.Store == nil {
		return security.SendAPIError(c, security.NewAPIError(http.StatusServiceUnavailable, security.ErrCodeInternal, "Protection storage is unavailable"))
	}
	mediaType, _, err := mime.ParseMediaType(c.Get("Content-Type"))
	if err != nil || mediaType != "application/json" {
		return security.SendAPIError(c, security.NewAPIError(http.StatusUnsupportedMediaType, security.ErrCodeInvalidRequest, "Expected application/json"))
	}
	if len(c.Body()) > 4096 {
		return security.SendAPIError(c, security.NewAPIError(http.StatusRequestEntityTooLarge, security.ErrCodeLimitExceeded, "Protection request is too large"))
	}
	req, err := decodeClusterProtection(c.Body())
	if err != nil {
		return security.SendAPIError(c, security.NewAPIError(http.StatusBadRequest, security.ErrCodeInvalidRequest, "Invalid cluster protection request"))
	}
	id := c.Params("id")
	ctx := c.Context()
	if _, err := s.cfg.Store.Queries().GetCluster(ctx, id); err != nil {
		return security.SendAPIError(c, security.NewAPIError(http.StatusNotFound, security.ErrCodeNotFound, "Cluster not found"))
	}
	if err := s.cfg.Store.SetClusterProtection(ctx, id, req); err != nil {
		return security.SendAPIError(c, security.NewAPIError(http.StatusInternalServerError, security.ErrCodeInternal, "Failed to save cluster protection"))
	}
	if req.Protected {
		s.revokeTerminals(id)
	}
	return c.JSON(req)
}
