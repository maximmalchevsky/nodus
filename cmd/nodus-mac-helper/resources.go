package main

import (
	"context"
	"fmt"
	"sort"
	"strconv"

	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/validation"

	"nodus/internal/kube"
)

const (
	maxListItems         = 2000
	listPageSize         = 500
	maxListPages         = 16
	maxEventMessageBytes = 4096
)

type ServiceInfo struct {
	UID          string   `json:"uid"`
	Name         string   `json:"name"`
	Namespace    string   `json:"namespace"`
	Type         string   `json:"type"`
	ClusterIP    string   `json:"clusterIP"`
	ExternalName string   `json:"externalName"`
	ExternalIPs  []string `json:"externalIPs"`
	Ports        []string `json:"ports"`
	Selector     []string `json:"selector"`
	CreatedAt    int64    `json:"createdAt"`
}

type ServicesResponse struct {
	Services  []ServiceInfo `json:"services"`
	Truncated bool          `json:"truncated"`
}

type IngressInfo struct {
	UID          string   `json:"uid"`
	Name         string   `json:"name"`
	Namespace    string   `json:"namespace"`
	IngressClass string   `json:"ingressClass"`
	Hosts        []string `json:"hosts"`
	Addresses    []string `json:"addresses"`
	Routes       []string `json:"routes"`
	TLSHosts     []string `json:"tlsHosts"`
	CreatedAt    int64    `json:"createdAt"`
}

type IngressesResponse struct {
	Ingresses []IngressInfo `json:"ingresses"`
	Truncated bool          `json:"truncated"`
}

type EventInfo struct {
	UID       string `json:"uid"`
	Name      string `json:"name"`
	Namespace string `json:"namespace"`
	Type      string `json:"type"`
	Reason    string `json:"reason"`
	Object    string `json:"object"`
	Message   string `json:"message"`
	Source    string `json:"source"`
	Count     int    `json:"count"`
	LastSeen  int64  `json:"lastSeen"`
	FirstSeen int64  `json:"firstSeen"`
	CreatedAt int64  `json:"createdAt"`
}

type EventsResponse struct {
	Events    []EventInfo `json:"events"`
	Truncated bool        `json:"truncated"`
}

func validateOptionalNamespace(ns string) string {
	if ns != "" && len(validation.IsDNS1123Label(ns)) > 0 {
		return errInvalidRequest
	}
	return ""
}

func listBounded[T any, R any](
	ctx context.Context,
	fetch func(ctx context.Context, opts metav1.ListOptions) ([]T, string, error),
	mapItem func(*T) R,
) ([]R, bool, string) {
	items := make([]R, 0)
	seenContinue := make(map[string]struct{})
	continueToken := ""
	truncated := false
	pages := 0

	for len(items) < maxListItems {
		if err := ctx.Err(); err != nil {
			return nil, false, classifyError(err)
		}
		if pages >= maxListPages {
			truncated = true
			break
		}
		pages++

		limit := int64(listPageSize)
		if remaining := int64(maxListItems - len(items)); remaining < limit {
			limit = remaining
		}

		pageItems, nextContinue, err := fetch(ctx, metav1.ListOptions{
			Limit:    limit,
			Continue: continueToken,
		})
		if err != nil {
			return nil, false, classifyError(err)
		}

		for i := range pageItems {
			if len(items) >= maxListItems {
				truncated = true
				break
			}
			items = append(items, mapItem(&pageItems[i]))
		}

		if truncated || nextContinue == "" {
			break
		}
		if len(items) >= maxListItems {
			truncated = true
			break
		}
		if _, dup := seenContinue[nextContinue]; dup || nextContinue == continueToken {
			truncated = true
			break
		}
		seenContinue[nextContinue] = struct{}{}
		continueToken = nextContinue
	}

	return items, truncated, ""
}

func runServices(ctx context.Context, parsed *kube.ParsedConfig, req Request) any {
	if errCode := validateOptionalNamespace(req.Namespace); errCode != "" {
		return ErrorResponse{Error: errCode}
	}
	client, errCode := newClientForContext(parsed, req.Context)
	if errCode != "" {
		return ErrorResponse{Error: errCode}
	}

	items, truncated, errCode := listBounded(ctx, func(ctx context.Context, opts metav1.ListOptions) ([]corev1.Service, string, error) {
		list, err := client.Clientset().CoreV1().Services(req.Namespace).List(ctx, opts)
		if err != nil {
			return nil, "", err
		}
		return list.Items, list.Continue, nil
	}, mapService)
	if errCode != "" {
		return ErrorResponse{Error: errCode}
	}

	return ServicesResponse{
		Services:  items,
		Truncated: truncated,
	}
}

func runIngresses(ctx context.Context, parsed *kube.ParsedConfig, req Request) any {
	if errCode := validateOptionalNamespace(req.Namespace); errCode != "" {
		return ErrorResponse{Error: errCode}
	}
	client, errCode := newClientForContext(parsed, req.Context)
	if errCode != "" {
		return ErrorResponse{Error: errCode}
	}

	items, truncated, errCode := listBounded(ctx, func(ctx context.Context, opts metav1.ListOptions) ([]networkingv1.Ingress, string, error) {
		list, err := client.Clientset().NetworkingV1().Ingresses(req.Namespace).List(ctx, opts)
		if err != nil {
			return nil, "", err
		}
		return list.Items, list.Continue, nil
	}, mapIngress)
	if errCode != "" {
		return ErrorResponse{Error: errCode}
	}

	return IngressesResponse{
		Ingresses: items,
		Truncated: truncated,
	}
}

func runEvents(ctx context.Context, parsed *kube.ParsedConfig, req Request) any {
	if errCode := validateOptionalNamespace(req.Namespace); errCode != "" {
		return ErrorResponse{Error: errCode}
	}
	client, errCode := newClientForContext(parsed, req.Context)
	if errCode != "" {
		return ErrorResponse{Error: errCode}
	}

	items, truncated, errCode := listBounded(ctx, func(ctx context.Context, opts metav1.ListOptions) ([]corev1.Event, string, error) {
		list, err := client.Clientset().CoreV1().Events(req.Namespace).List(ctx, opts)
		if err != nil {
			return nil, "", err
		}
		return list.Items, list.Continue, nil
	}, mapEvent)
	if errCode != "" {
		return ErrorResponse{Error: errCode}
	}

	sort.Slice(items, func(i, j int) bool {
		if items[i].LastSeen != items[j].LastSeen {
			return items[i].LastSeen > items[j].LastSeen
		}
		if items[i].Namespace != items[j].Namespace {
			return items[i].Namespace < items[j].Namespace
		}
		if items[i].Name != items[j].Name {
			return items[i].Name < items[j].Name
		}
		return items[i].UID < items[j].UID
	})

	return EventsResponse{
		Events:    items,
		Truncated: truncated,
	}
}

func appendUnique(dst []string, seen map[string]struct{}, val string) []string {
	if val == "" {
		return dst
	}
	if _, dup := seen[val]; dup {
		return dst
	}
	seen[val] = struct{}{}
	return append(dst, val)
}

func mapService(svc *corev1.Service) ServiceInfo {
	svcType := string(svc.Spec.Type)
	if svcType == "" {
		svcType = string(corev1.ServiceTypeClusterIP)
	}
	clusterIP := svc.Spec.ClusterIP
	if clusterIP == "" {
		clusterIP = "None"
	}

	seenExt := make(map[string]struct{})
	externalIPs := make([]string, 0)
	for i := range svc.Status.LoadBalancer.Ingress {
		ing := &svc.Status.LoadBalancer.Ingress[i]
		addr := ing.IP
		if addr == "" {
			addr = ing.Hostname
		}
		externalIPs = appendUnique(externalIPs, seenExt, addr)
	}
	for _, ip := range svc.Spec.ExternalIPs {
		externalIPs = appendUnique(externalIPs, seenExt, ip)
	}

	ports := make([]string, 0, len(svc.Spec.Ports))
	for i := range svc.Spec.Ports {
		p := &svc.Spec.Ports[i]
		proto := string(p.Protocol)
		if proto == "" {
			proto = string(corev1.ProtocolTCP)
		}
		entry := strconv.Itoa(int(p.Port))
		if p.NodePort != 0 {
			entry += ":" + strconv.Itoa(int(p.NodePort))
		}
		entry += "/" + proto
		if p.Name != "" {
			entry = p.Name + " " + entry
		}
		ports = append(ports, entry)
	}

	selector := make([]string, 0, len(svc.Spec.Selector))
	if len(svc.Spec.Selector) > 0 {
		keys := make([]string, 0, len(svc.Spec.Selector))
		for k := range svc.Spec.Selector {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			selector = append(selector, fmt.Sprintf("%s=%s", k, svc.Spec.Selector[k]))
		}
	}

	var createdAt int64
	if !svc.CreationTimestamp.IsZero() {
		createdAt = svc.CreationTimestamp.Unix()
	}

	return ServiceInfo{
		UID:          string(svc.UID),
		Name:         svc.Name,
		Namespace:    svc.Namespace,
		Type:         svcType,
		ClusterIP:    clusterIP,
		ExternalName: svc.Spec.ExternalName,
		ExternalIPs:  externalIPs,
		Ports:        ports,
		Selector:     selector,
		CreatedAt:    createdAt,
	}
}

func formatIngressBackend(backend *networkingv1.IngressBackend) string {
	if backend == nil {
		return ""
	}
	if backend.Service != nil {
		name := backend.Service.Name
		port := backend.Service.Port.Name
		if port == "" && backend.Service.Port.Number != 0 {
			port = strconv.Itoa(int(backend.Service.Port.Number))
		}
		if port != "" {
			return name + ":" + port
		}
		return name
	}
	if backend.Resource != nil {
		if backend.Resource.Kind != "" && backend.Resource.Name != "" {
			return backend.Resource.Kind + "/" + backend.Resource.Name
		}
		if backend.Resource.Name != "" {
			return backend.Resource.Name
		}
		return backend.Resource.Kind
	}
	return ""
}

func mapIngress(ing *networkingv1.Ingress) IngressInfo {
	// Do not read metadata.annotations; use only the typed spec.ingressClassName field.
	ingressClass := ""
	if ing.Spec.IngressClassName != nil {
		ingressClass = *ing.Spec.IngressClassName
	}

	seenHosts := make(map[string]struct{})
	hosts := make([]string, 0)
	seenRoutes := make(map[string]struct{})
	routes := make([]string, 0)

	if def := formatIngressBackend(ing.Spec.DefaultBackend); def != "" {
		routes = appendUnique(routes, seenRoutes, "default -> "+def)
	}

	for i := range ing.Spec.Rules {
		rule := &ing.Spec.Rules[i]
		host := rule.Host
		if host == "" {
			host = "*"
		}
		hosts = appendUnique(hosts, seenHosts, host)
		if rule.HTTP == nil {
			continue
		}
		for j := range rule.HTTP.Paths {
			p := &rule.HTTP.Paths[j]
			path := p.Path
			if path == "" {
				path = "/"
			}
			route := host + path
			if backend := formatIngressBackend(&p.Backend); backend != "" {
				route += " -> " + backend
			}
			routes = appendUnique(routes, seenRoutes, route)
		}
	}

	seenAddrs := make(map[string]struct{})
	addresses := make([]string, 0)
	for i := range ing.Status.LoadBalancer.Ingress {
		lb := &ing.Status.LoadBalancer.Ingress[i]
		addr := lb.IP
		if addr == "" {
			addr = lb.Hostname
		}
		addresses = appendUnique(addresses, seenAddrs, addr)
	}

	// Only expose TLS hostnames, never Secret names.
	seenTLS := make(map[string]struct{})
	tlsHosts := make([]string, 0)
	for i := range ing.Spec.TLS {
		for _, h := range ing.Spec.TLS[i].Hosts {
			tlsHosts = appendUnique(tlsHosts, seenTLS, h)
		}
	}

	var createdAt int64
	if !ing.CreationTimestamp.IsZero() {
		createdAt = ing.CreationTimestamp.Unix()
	}

	return IngressInfo{
		UID:          string(ing.UID),
		Name:         ing.Name,
		Namespace:    ing.Namespace,
		IngressClass: ingressClass,
		Hosts:        hosts,
		Addresses:    addresses,
		Routes:       routes,
		TLSHosts:     tlsHosts,
		CreatedAt:    createdAt,
	}
}

func mapEvent(ev *corev1.Event) EventInfo {
	evType := ev.Type
	if evType == "" {
		evType = corev1.EventTypeNormal
	}

	object := ev.InvolvedObject.Name
	if ev.InvolvedObject.Kind != "" && ev.InvolvedObject.Name != "" {
		object = ev.InvolvedObject.Kind + "/" + ev.InvolvedObject.Name
	} else if ev.InvolvedObject.Kind != "" {
		object = ev.InvolvedObject.Kind
	}

	source := ""
	switch {
	case ev.Source.Component != "" && ev.Source.Host != "":
		source = ev.Source.Component + "/" + ev.Source.Host
	case ev.Source.Component != "":
		source = ev.Source.Component
	case ev.Source.Host != "":
		source = ev.Source.Host
	case ev.ReportingController != "" && ev.ReportingInstance != "":
		source = ev.ReportingController + "/" + ev.ReportingInstance
	case ev.ReportingController != "":
		source = ev.ReportingController
	default:
		source = ev.ReportingInstance
	}

	count := 1
	if ev.Series != nil && ev.Series.Count > 0 {
		count = int(ev.Series.Count)
	} else if ev.Count > 0 {
		count = int(ev.Count)
	}

	var createdAt int64
	if !ev.CreationTimestamp.IsZero() {
		createdAt = ev.CreationTimestamp.Unix()
	}

	var lastSeen int64
	switch {
	case ev.Series != nil && !ev.Series.LastObservedTime.IsZero():
		lastSeen = ev.Series.LastObservedTime.Unix()
	case !ev.LastTimestamp.IsZero():
		lastSeen = ev.LastTimestamp.Unix()
	case !ev.EventTime.IsZero():
		lastSeen = ev.EventTime.Unix()
	default:
		lastSeen = createdAt
	}

	var firstSeen int64
	switch {
	case !ev.FirstTimestamp.IsZero():
		firstSeen = ev.FirstTimestamp.Unix()
	case !ev.EventTime.IsZero():
		firstSeen = ev.EventTime.Unix()
	default:
		firstSeen = createdAt
	}

	return EventInfo{
		UID:       string(ev.UID),
		Name:      ev.Name,
		Namespace: ev.Namespace,
		Type:      evType,
		Reason:    ev.Reason,
		Object:    object,
		Message:   capMessage(ev.Message, maxEventMessageBytes),
		Source:    source,
		Count:     count,
		LastSeen:  lastSeen,
		FirstSeen: firstSeen,
		CreatedAt: createdAt,
	}
}

func capMessage(s string, maxBytes int) string {
	if len(s) <= maxBytes {
		return s
	}
	return string(trimIncompleteUTF8([]byte(s[:maxBytes])))
}
