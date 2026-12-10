package fixture_test

import (
	"context"
	"slices"
	"testing"

	"nodus/internal/fixture"
	"nodus/internal/kube"
)

func TestCertificateFixtureCalendar(t *testing.T) {
	f, err := fixture.NewFakeK8sServer()
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	f.EnableCertificateScenarios()
	cfg, err := f.GenerateKubeconfig("certificate-fixture", "")
	if err != nil {
		t.Fatal(err)
	}
	c, err := kube.NewK8sClient(cfg)
	if err != nil {
		t.Fatal(err)
	}
	got, err := c.ListCertificateCalendar(context.Background(), "apps")
	if err != nil || got.IngressStatus != "complete" || len(got.Certificates) != 3 {
		t.Fatalf("unexpected fixture calendar: %+v, %v", got, err)
	}
	i := slices.IndexFunc(got.Certificates, func(row kube.CalendarCertificate) bool { return row.Name == "web-cert" })
	if i < 0 {
		t.Fatal("missing web certificate")
	}
	row := got.Certificates[i]
	if row.NotAfter == nil || row.RenewalTime == nil || row.Issuing == nil || !slices.Equal(row.Ingresses, []string{"web-ingress"}) {
		t.Fatalf("incomplete web certificate fixture: %+v", row)
	}
	if f.MutationCount() != 0 {
		t.Fatal("calendar sent a mutation")
	}
}
