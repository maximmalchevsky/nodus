package security

import (
	"net/http"
	"net/url"
	"strings"

	"github.com/gofiber/fiber/v3"
)

type GuardConfig struct {
	AllowedHosts   []string
	AllowedOrigins []string
	Sessions       *SessionManager
	IsSecureCookie bool
}

type SecurityGuard struct {
	cfg GuardConfig
}

func NewSecurityGuard(cfg GuardConfig) *SecurityGuard {
	return &SecurityGuard{cfg: cfg}
}

// HostGuard checks if the Host header matches allowed hosts.
func (g *SecurityGuard) HostGuard() fiber.Handler {
	return func(c fiber.Ctx) error {
		host := c.Host()
		if len(g.cfg.AllowedHosts) > 0 {
			matched := false
			for _, allowed := range g.cfg.AllowedHosts {
				if strings.EqualFold(host, allowed) || strings.EqualFold(strings.Split(host, ":")[0], allowed) {
					matched = true
					break
				}
			}
			if !matched {
				return SendAPIError(c, NewAPIErrorWithSource(http.StatusForbidden, ErrCodeForbidden, "Host not allowed", ErrorSourceNodus))
			}
		}
		return c.Next()
	}
}

// SecurityHeaders adds safe response headers and sets Cache-Control: no-store for /api/.
func (g *SecurityGuard) SecurityHeaders() fiber.Handler {
	return func(c fiber.Ctx) error {
		c.Set("X-Content-Type-Options", "nosniff")
		c.Set("X-Frame-Options", "DENY")
		if strings.HasPrefix(c.Path(), "/api/") {
			c.Set("Cache-Control", "no-store")
		}
		return c.Next()
	}
}

// CSRFAndOriginGuard checks Origin and CSRF token for unsafe HTTP methods (POST, PUT, DELETE, PATCH).
func (g *SecurityGuard) CSRFAndOriginGuard() fiber.Handler {
	return func(c fiber.Ctx) error {
		// Sec-Fetch-Site check
		fetchSite := c.Get("Sec-Fetch-Site")
		if strings.EqualFold(fetchSite, "cross-site") {
			return SendAPIError(c, NewAPIErrorWithSource(http.StatusForbidden, ErrCodeForbidden, "Cross-site request rejected", ErrorSourceNodus))
		}

		method := c.Method()
		isUnsafe := method == fiber.MethodPost || method == fiber.MethodPut ||
			method == fiber.MethodDelete || method == fiber.MethodPatch

		if !isUnsafe {
			return c.Next()
		}

		// Check Origin if present
		origin := c.Get("Origin")
		if origin != "" {
			if !g.IsOriginAllowed(origin) {
				return SendAPIError(c, NewAPIErrorWithSource(http.StatusForbidden, ErrCodeForbidden, "Origin not allowed", ErrorSourceNodus))
			}
		}

		// Check CSRF token
		sessionCookie := c.Cookies(SessionCookieName)
		csrfToken := c.Get("X-CSRF-Token")

		if sessionCookie == "" || csrfToken == "" {
			return SendAPIError(c, NewAPIErrorWithSource(http.StatusForbidden, ErrCodeForbidden, "Missing session or CSRF token", ErrorSourceSession))
		}

		if !g.cfg.Sessions.ValidateCSRF(sessionCookie, csrfToken) {
			return SendAPIError(c, NewAPIErrorWithSource(http.StatusForbidden, ErrCodeForbidden, "Invalid CSRF token", ErrorSourceSession))
		}

		return c.Next()
	}
}

// IsOriginAllowed checks if the origin is a valid serialized http(s) origin in the allowlist.
// Origin must NOT contain userinfo, path (other than empty or "/"), query, or fragment.
func (g *SecurityGuard) IsOriginAllowed(origin string) bool {
	if origin == "" {
		return false
	}
	u, err := url.Parse(origin)
	if err != nil {
		return false
	}

	// Must be http or https
	if u.Scheme != "http" && u.Scheme != "https" {
		return false
	}

	// Must NOT contain userinfo, query, or fragment
	if u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return false
	}

	// Path must be empty or "/"
	if u.Path != "" && u.Path != "/" {
		return false
	}

	// Host must not be empty
	if u.Host == "" {
		return false
	}

	originHost := u.Host
	originSchemeHost := u.Scheme + "://" + u.Host

	for _, allowed := range g.cfg.AllowedOrigins {
		if strings.EqualFold(allowed, "*") {
			continue // No wildcard CORS allowed
		}
		if strings.EqualFold(origin, allowed) || strings.EqualFold(originSchemeHost, allowed) {
			return true
		}
		// Also allow host match without scheme
		if strings.EqualFold(originHost, allowed) {
			return true
		}
	}
	return false
}

// AllowedOrigins returns the configured allowed origins.
func (g *SecurityGuard) AllowedOrigins() []string {
	return g.cfg.AllowedOrigins
}
