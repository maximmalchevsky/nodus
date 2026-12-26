package main

import (
	"context"

	"k8s.io/apimachinery/pkg/util/validation"

	"nodus/internal/kube"
)

type HealthResponse struct {
	Health kube.HealthSummary `json:"health"`
}

type IncidentsResponse struct {
	Incidents kube.IncidentSnapshot `json:"incidents"`
}

type CertificatesResponse struct {
	Certificates kube.CertificateCalendar `json:"certificates"`
}

type MetricsResponse struct {
	Metrics kube.ResourceMetrics `json:"metrics"`
}

func runHealth(ctx context.Context, parsed *kube.ParsedConfig, req Request) any {
	if req.Namespace != "" || req.Resource != "" || req.Name != "" || req.UID != "" || req.Container != "" {
		return ErrorResponse{Error: errInvalidRequest}
	}

	client, errCode := newClientForContext(parsed, req.Context)
	if errCode != "" {
		return ErrorResponse{Error: errCode}
	}

	summary, err := client.GetHealthSummary(ctx)
	if err != nil {
		return ErrorResponse{Error: classifyError(err)}
	}
	normalizeHealthSummary(&summary)
	return HealthResponse{Health: summary}
}

func runIncidents(ctx context.Context, parsed *kube.ParsedConfig, req Request) any {
	if req.Resource != "" || req.Name != "" || req.UID != "" || req.Container != "" {
		return ErrorResponse{Error: errInvalidRequest}
	}
	if errCode := validateOptionalNamespace(req.Namespace); errCode != "" {
		return ErrorResponse{Error: errCode}
	}

	client, errCode := newClientForContext(parsed, req.Context)
	if errCode != "" {
		return ErrorResponse{Error: errCode}
	}

	snapshot, err := client.GetIncidentSnapshot(ctx, req.Namespace)
	if err != nil {
		return ErrorResponse{Error: classifyError(err)}
	}
	normalizeIncidentSnapshot(&snapshot)
	return IncidentsResponse{Incidents: snapshot}
}

func runCertificates(ctx context.Context, parsed *kube.ParsedConfig, req Request) any {
	if req.Resource != "" || req.Name != "" || req.UID != "" || req.Container != "" {
		return ErrorResponse{Error: errInvalidRequest}
	}
	if req.Namespace == "" || len(validation.IsDNS1123Label(req.Namespace)) > 0 {
		return ErrorResponse{Error: errInvalidRequest}
	}

	client, errCode := newClientForContext(parsed, req.Context)
	if errCode != "" {
		return ErrorResponse{Error: errCode}
	}

	cal, err := client.ListCertificateCalendar(ctx, req.Namespace)
	if err != nil {
		return ErrorResponse{Error: classifyError(err)}
	}
	normalizeCertificateCalendar(&cal)
	return CertificatesResponse{Certificates: cal}
}

func runMetrics(ctx context.Context, parsed *kube.ParsedConfig, req Request) any {
	if req.Container != "" {
		return ErrorResponse{Error: errInvalidRequest}
	}
	if req.Name == "" || req.UID == "" || len(req.UID) > 128 {
		return ErrorResponse{Error: errInvalidRequest}
	}
	if len(validation.IsDNS1123Subdomain(req.Name)) > 0 {
		return ErrorResponse{Error: errInvalidRequest}
	}

	switch req.Resource {
	case "pods":
		if req.Namespace == "" || len(validation.IsDNS1123Label(req.Namespace)) > 0 {
			return ErrorResponse{Error: errInvalidRequest}
		}
	case "nodes":
		if req.Namespace != "" {
			return ErrorResponse{Error: errInvalidRequest}
		}
	default:
		return ErrorResponse{Error: errInvalidRequest}
	}

	client, errCode := newClientForContext(parsed, req.Context)
	if errCode != "" {
		return ErrorResponse{Error: errCode}
	}

	metrics, err := client.GetResourceMetrics(ctx, req.Namespace, req.Name, req.UID)
	if err != nil {
		return ErrorResponse{Error: classifyError(err)}
	}
	return MetricsResponse{Metrics: metrics}
}

func normalizeHealthSummary(s *kube.HealthSummary) {
	if s.Issues == nil {
		s.Issues = make([]kube.HealthIssue, 0)
	}
	if s.Restarts == nil {
		s.Restarts = make([]kube.HealthRestart, 0)
	}
}

func normalizeIncidentSnapshot(s *kube.IncidentSnapshot) {
	if s.Groups == nil {
		s.Groups = make([]kube.IncidentGroup, 0)
	}
	if s.NodeTaints == nil {
		s.NodeTaints = make([]string, 0)
	}
	for i := range s.Groups {
		if s.Groups[i].Members == nil {
			s.Groups[i].Members = make([]kube.IncidentMember, 0)
		}
		for j := range s.Groups[i].Members {
			m := &s.Groups[i].Members[j]
			if m.Images == nil {
				m.Images = make([]string, 0)
			}
			if m.Events == nil {
				m.Events = make([]kube.IncidentEvidence, 0)
			}
			if m.Scheduling != nil {
				if m.Scheduling.Requests == nil {
					m.Scheduling.Requests = make([]string, 0)
				}
				if m.Scheduling.NodeSelector == nil {
					m.Scheduling.NodeSelector = make([]string, 0)
				}
				if m.Scheduling.Tolerations == nil {
					m.Scheduling.Tolerations = make([]string, 0)
				}
				if m.Scheduling.Affinity == nil {
					m.Scheduling.Affinity = make([]string, 0)
				}
				if m.Scheduling.Claims == nil {
					m.Scheduling.Claims = make([]string, 0)
				}
			}
		}
	}
}

func normalizeCertificateCalendar(c *kube.CertificateCalendar) {
	if c.Certificates == nil {
		c.Certificates = make([]kube.CalendarCertificate, 0)
	}
	for i := range c.Certificates {
		if c.Certificates[i].Ingresses == nil {
			c.Certificates[i].Ingresses = make([]string, 0)
		}
	}
}
