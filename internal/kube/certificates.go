package kube

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/validation"
	"nodus/internal/security"
)

const certificatePageSize = 100
const certificateMaxPages = 4

var certificateTarget = ResourceTarget{Group: "cert-manager.io", Version: "v1", Resource: "certificates"}
var certificateIngressTarget = ResourceTarget{Group: "networking.k8s.io", Version: "v1", Resource: "ingresses"}

type CertificateCondition struct {
	Status      string `json:"status"`
	Observation string `json:"observation"`
}

type CalendarCertificate struct {
	Name        string                `json:"name"`
	Namespace   string                `json:"namespace"`
	NotAfter    *time.Time            `json:"notAfter,omitempty"`
	RenewalTime *time.Time            `json:"renewalTime,omitempty"`
	Ready       *CertificateCondition `json:"ready,omitempty"`
	Issuing     *CertificateCondition `json:"issuing,omitempty"`
	Ingresses   []string              `json:"ingresses"`
}

type CertificateCalendar struct {
	Certificates  []CalendarCertificate `json:"certificates"`
	IngressStatus string                `json:"ingressStatus"`
}

type calendarObject struct {
	metav1.TypeMeta
	Metadata struct {
		Name       string `json:"name"`
		Namespace  string `json:"namespace"`
		Generation int64  `json:"generation"`
	} `json:"metadata"`
	Spec struct {
		SecretName string `json:"secretName"`
		TLS        []struct {
			SecretName string `json:"secretName"`
		} `json:"tls"`
	} `json:"spec"`
	Status struct {
		NotAfter    string `json:"notAfter"`
		RenewalTime string `json:"renewalTime"`
		Conditions  []struct {
			Type               string `json:"type"`
			Status             string `json:"status"`
			ObservedGeneration int64  `json:"observedGeneration"`
		} `json:"conditions"`
	} `json:"status"`
}

func calendarLimit() error {
	return security.NewAPIError(422, security.ErrCodeLimitExceeded, "Too many items to display in this namespace")
}

func (c *K8sClient) scanCalendar(ctx context.Context, target ResourceTarget, kind, ns string, visit func(calendarObject)) (int, error) {
	q := url.Values{"limit": {strconv.Itoa(certificatePageSize)}}
	seenTokens, seenNames := map[string]bool{}, map[string]bool{}
	for range certificateMaxPages {
		body, status, err := c.genericGET(ctx, target, ns, "", "application/json", q)
		if err != nil {
			return status, err
		}
		if status != http.StatusOK {
			return status, badPayload()
		}
		var page struct {
			metav1.TypeMeta
			Metadata metav1.ListMeta  `json:"metadata"`
			Items    []calendarObject `json:"items"`
		}
		if json.Unmarshal(body, &page) != nil || page.APIVersion != apiVersion(target) || page.Kind != kind+"List" || page.Items == nil {
			return status, badPayload()
		}
		if len(page.Items) > certificatePageSize {
			return status, calendarLimit()
		}
		for _, item := range page.Items {
			if item.Metadata.Namespace != ns || len(validation.IsDNS1123Subdomain(item.Metadata.Name)) != 0 || seenNames[item.Metadata.Name] ||
				(item.APIVersion != "" && item.APIVersion != page.APIVersion) || (item.Kind != "" && item.Kind != kind) {
				return status, badPayload()
			}
			seenNames[item.Metadata.Name] = true
			visit(item)
		}
		next := page.Metadata.Continue
		if next == "" {
			return status, nil
		}
		if seenTokens[next] || len(next) > 16384 {
			return status, badPayload()
		}
		seenTokens[next] = true
		q.Set("continue", next)
	}
	return http.StatusOK, calendarLimit()
}

func calendarTime(s string) *time.Time {
	t, err := time.Parse(time.RFC3339, s)
	if err != nil {
		return nil
	}
	return &t
}

func (c *K8sClient) ListCertificateCalendar(ctx context.Context, ns string) (CertificateCalendar, error) {
	if len(validation.IsDNS1123Label(ns)) != 0 {
		return CertificateCalendar{}, security.NewAPIError(400, security.ErrCodeInvalidRequest, "Select one valid namespace")
	}
	out := CertificateCalendar{Certificates: []CalendarCertificate{}, IngressStatus: "complete"}
	bySecret := map[string][]int{}
	status, err := c.scanCalendar(ctx, certificateTarget, "Certificate", ns, func(item calendarObject) {
		row := CalendarCertificate{Name: item.Metadata.Name, Namespace: ns, NotAfter: calendarTime(item.Status.NotAfter), RenewalTime: calendarTime(item.Status.RenewalTime), Ingresses: []string{}}
		for _, cond := range item.Status.Conditions {
			if cond.Status != "True" && cond.Status != "False" && cond.Status != "Unknown" {
				continue
			}
			observation := "unknown"
			if cond.ObservedGeneration > 0 && item.Metadata.Generation > 0 {
				if cond.ObservedGeneration < item.Metadata.Generation {
					observation = "stale"
				}
				if cond.ObservedGeneration == item.Metadata.Generation {
					observation = "current"
				}
			}
			projected := &CertificateCondition{Status: cond.Status, Observation: observation}
			switch cond.Type {
			case "Ready":
				row.Ready = projected
			case "Issuing":
				row.Issuing = projected
			}
		}
		if secret := item.Spec.SecretName; secret != "" {
			bySecret[secret] = append(bySecret[secret], len(out.Certificates))
		}
		out.Certificates = append(out.Certificates, row)
	})
	if err != nil {
		if status == http.StatusNotFound {
			err = security.NewAPIError(404, "CERTIFICATE_API_UNAVAILABLE", "Certificate API unavailable for this namespace")
		}
		return CertificateCalendar{}, err
	}
	if len(bySecret) == 0 {
		return out, nil
	}
	status, err = c.scanCalendar(ctx, certificateIngressTarget, "Ingress", ns, func(item calendarObject) {
		seen := map[int]bool{}
		for _, tls := range item.Spec.TLS {
			for _, i := range bySecret[tls.SecretName] {
				if !seen[i] {
					out.Certificates[i].Ingresses = append(out.Certificates[i].Ingresses, item.Metadata.Name)
					seen[i] = true
				}
			}
		}
	})
	if ctx.Err() != nil {
		return CertificateCalendar{}, ctx.Err()
	}
	if status == http.StatusUnauthorized {
		return CertificateCalendar{}, err
	}
	if err != nil {
		out.IngressStatus = "unavailable"
		if status == http.StatusForbidden {
			out.IngressStatus = "forbidden"
		}
		for i := range out.Certificates {
			out.Certificates[i].Ingresses = []string{}
		}
	} else {
		for i := range out.Certificates {
			sort.Strings(out.Certificates[i].Ingresses)
		}
	}
	return out, nil
}
