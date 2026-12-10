package httpapi

import (
	"context"
	"time"

	"github.com/gofiber/fiber/v3"
	"nodus/internal/kube"
)

func (s *Server) handleCertificateCalendar(c fiber.Ctx) error {
	return s.genericRequest(c, func(ctx context.Context, client *kube.K8sClient) error {
		ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
		defer cancel()
		calendar, err := client.ListCertificateCalendar(ctx, c.Query("namespace"))
		if err != nil {
			return err
		}
		return c.JSON(calendar)
	})
}
