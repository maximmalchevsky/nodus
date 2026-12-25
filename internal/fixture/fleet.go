package fixture

import (
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	"k8s.io/apimachinery/pkg/util/intstr"
)

// EnableFleetVariant modifies the existing synthetic apps/web-frontend Deployment
// (image ghcr.io/nodus/frontend:v2.0, replicas 4, CPU request 250m, HTTP readinessProbe)
// so a second fixture instance can be compared against the default fixture in multi-cluster
// fleet comparison tests. Additive and idempotent with existing scenarios.
func (f *FakeK8sServer) EnableFleetVariant() {
	f.mu.Lock()
	defer f.mu.Unlock()

	four := int32(4)
	for i := range f.deployments {
		d := &f.deployments[i]
		if d.Namespace != "apps" || d.Name != "web-frontend" {
			continue
		}
		d.Spec.Replicas = &four
		if d.ResourceVersion == "901" {
			d.ResourceVersion = "902"
		}
		for j := range d.Spec.Template.Spec.Containers {
			c := &d.Spec.Template.Spec.Containers[j]
			if c.Name != "frontend" {
				continue
			}
			c.Image = "ghcr.io/nodus/frontend:v2.0"
			if c.Resources.Requests == nil {
				c.Resources.Requests = corev1.ResourceList{}
			}
			c.Resources.Requests[corev1.ResourceCPU] = resource.MustParse("250m")
			c.ReadinessProbe = &corev1.Probe{
				ProbeHandler: corev1.ProbeHandler{
					HTTPGet: &corev1.HTTPGetAction{
						Path: "/healthz",
						Port: intstr.FromInt32(8080),
					},
				},
				InitialDelaySeconds: 5,
				PeriodSeconds:       10,
			}
		}
		return
	}
}
