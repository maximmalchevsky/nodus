package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/gofiber/fiber/v3"
	"nodus/internal/clusters"
	"nodus/internal/kube"
	"nodus/internal/portforward"
	"nodus/internal/security"
)

func portForwardNoStore(c fiber.Ctx) error {
	parts := strings.Split(c.Path(), "/")
	if len(parts) >= 6 && strings.EqualFold(strings.Join(parts[1:4], "/"), "api/v1/clusters") && strings.EqualFold(parts[5], "port-forward") {
		c.Set("Cache-Control", "no-store")
	}
	return c.Next()
}

func forwardConnection(inst *clusters.ClusterInstance) portforward.Connection {
	return portforward.Connection{ID: inst.ID, Generation: inst.Generation, Context: inst.Context()}
}

func (s *Server) portForwardRequest(c fiber.Ctx, fn func(context.Context, *clusters.ClusterInstance) error) error {
	c.Set("Cache-Control", "no-store")
	if s.cfg.PortForward == nil {
		return security.NewAPIErrorWithSource(403, security.ErrCodeForbidden, "Port-forward is disabled", security.ErrorSourceNodus)
	}
	if _, ok := s.cfg.Sessions.GetSession(c.Cookies(security.SessionCookieName)); !ok {
		return security.NewAPIError(401, security.ErrCodeUnauthorized, "Browser session required")
	}
	if c.Method() != http.MethodGet && !s.cfg.SecurityGuard.IsOriginAllowed(c.Get("Origin")) {
		return security.NewAPIErrorWithSource(403, security.ErrCodeForbidden, "Allowed Origin required", security.ErrorSourceNodus)
	}
	inst, ok := s.cfg.Registry.Get(c.Params("id"))
	if !ok {
		return security.NewAPIError(404, security.ErrCodeNotFound, "Cluster not found")
	}
	ctx, cancel := context.WithTimeout(c.Context(), 8*time.Second)
	defer cancel()
	stop := context.AfterFunc(inst.Context(), cancel)
	defer stop()
	if inst.Context().Err() != nil {
		return security.NewAPIError(409, security.ErrCodeResourceChanged, "Connection changed")
	}
	err := fn(ctx, inst)
	if err == nil {
		return nil
	}
	switch {
	case errors.Is(err, portforward.ErrPoolExhausted):
		return security.NewAPIError(409, "PORT_FORWARD_POOL_EXHAUSTED", "No port-forward slots available")
	case errors.Is(err, portforward.ErrInvalidTarget):
		return security.NewAPIError(400, security.ErrCodeInvalidRequest, "Invalid port-forward target")
	case errors.Is(err, portforward.ErrSessionNotFound):
		return security.NewAPIError(404, security.ErrCodeNotFound, "Port-forward session not found")
	case errors.Is(err, portforward.ErrConnectionClosed):
		return security.NewAPIError(409, security.ErrCodeResourceChanged, "Connection changed")
	case errors.Is(err, portforward.ErrManagerClosed):
		return security.NewAPIError(503, "PORT_FORWARD_UNAVAILABLE", "Port-forward is shutting down")
	default:
		return security.SanitizeK8sError(err)
	}
}

func (s *Server) handleListPortForwards(c fiber.Ctx) error {
	return s.portForwardRequest(c, func(_ context.Context, inst *clusters.ClusterInstance) error {
		return c.JSON(fiber.Map{"sessions": s.cfg.PortForward.List(forwardConnection(inst))})
	})
}
func (s *Server) handlePortForwardCandidates(c fiber.Ctx) error {
	return s.portForwardRequest(c, func(ctx context.Context, inst *clusters.ClusterInstance) error {
		p, err := strconv.ParseUint(c.Query("port"), 10, 16)
		if err != nil || p == 0 {
			return portforward.ErrInvalidTarget
		}
		target := portforward.Target{Resource: "services", Namespace: c.Query("namespace"), Name: c.Query("name"), UID: c.Query("uid"), Port: uint16(p)}
		pods, err := inst.Client.ListPortForwardCandidates(ctx, target)
		if err != nil {
			return err
		}
		return c.JSON(fiber.Map{"pods": pods})
	})
}
func (s *Server) handleStartPortForward(c fiber.Ctx) error {
	return s.portForwardRequest(c, func(ctx context.Context, inst *clusters.ClusterInstance) error {
		if err := s.checkClusterWritable(ctx, inst.ID); err != nil {
			return err
		}
		media, _, err := mime.ParseMediaType(c.Get("Content-Type"))
		if err != nil || media != "application/json" {
			return security.NewAPIError(415, security.ErrCodeInvalidRequest, "Expected application/json")
		}
		if len(c.Body()) > 4096 {
			return security.NewAPIError(413, security.ErrCodeLimitExceeded, "Port-forward request is too large")
		}
		var input struct {
			portforward.Target
			PodName json.RawMessage `json:"podName"`
			PodUID  json.RawMessage `json:"podUid"`
		}
		d := json.NewDecoder(bytes.NewReader(c.Body()))
		d.DisallowUnknownFields()
		if d.Decode(&input) != nil || d.Decode(new(any)) != io.EOF {
			return portforward.ErrInvalidTarget
		}
		var choice *kube.PortForwardPodChoice
		if input.PodName != nil || input.PodUID != nil {
			choice = &kube.PortForwardPodChoice{}
			if json.Unmarshal(input.PodName, &choice.Name) != nil || json.Unmarshal(input.PodUID, &choice.UID) != nil || choice.Name == "" || choice.UID == "" {
				return portforward.ErrInvalidTarget
			}
		}
		// Fiber query and path strings are borrowed; only JSON-decoded values and
		// the registered instance survive the end of this request.
		pod, err := inst.Client.ResolvePortForwardTarget(ctx, input.Target, choice)
		if err != nil {
			return err
		}
		session, err := s.cfg.PortForward.Start(forwardConnection(inst), input.Target, pod)
		if err != nil {
			return err
		}
		return c.Status(http.StatusAccepted).JSON(session)
	})
}
func (s *Server) handleStopPortForward(c fiber.Ctx) error {
	return s.portForwardRequest(c, func(_ context.Context, inst *clusters.ClusterInstance) error {
		if err := s.cfg.PortForward.Stop(forwardConnection(inst), c.Params("sessionId")); err != nil {
			return err
		}
		return c.SendStatus(http.StatusNoContent)
	})
}
