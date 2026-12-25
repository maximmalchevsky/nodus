package security

import (
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"errors"
	"net"
	"net/http"
	"strings"
	"syscall"

	"github.com/gofiber/fiber/v3"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
)

type ErrorCode string

const (
	ErrCodeInvalidRequest             ErrorCode = "INVALID_REQUEST"
	ErrCodeInvalidKubeconfig          ErrorCode = "INVALID_KUBECONFIG"
	ErrCodeUnsupportedAuth            ErrorCode = "UNSUPPORTED_AUTH"
	ErrCodePathNotAllowed             ErrorCode = "PATH_NOT_ALLOWED"
	ErrCodeInsecureTLSConfirmationReq ErrorCode = "INSECURE_TLS_CONFIRMATION_REQUIRED"
	ErrCodeImportExpired              ErrorCode = "IMPORT_EXPIRED"
	ErrCodeNotFound                   ErrorCode = "NOT_FOUND"
	ErrCodeUnauthorized               ErrorCode = "UNAUTHORIZED"
	ErrCodeForbidden                  ErrorCode = "FORBIDDEN"
	ErrCodeTLSError                   ErrorCode = "TLS_ERROR"
	ErrCodeUnreachable                ErrorCode = "UNREACHABLE"
	ErrCodeLimitExceeded              ErrorCode = "LIMIT_EXCEEDED"
	ErrCodeResourceChanged            ErrorCode = "RESOURCE_CHANGED"
	ErrCodeInternal                   ErrorCode = "INTERNAL"
)

const (
	ErrorSourceKubernetes = "kubernetes"
	ErrorSourceSession    = "session"
	ErrorSourceNodus      = "nodus"
)

type ErrorDetail struct {
	Code      ErrorCode `json:"code"`
	Message   string    `json:"message"`
	RequestID string    `json:"requestId"`
	Source    string    `json:"source,omitempty"`
}

type APIErrorResponse struct {
	Error ErrorDetail `json:"error"`
}

// APIError represents an operational error with status and code.
type APIError struct {
	Status    int
	Code      ErrorCode
	Message   string
	Source    string
	RequestID string
	RawErr    error
}

func (e *APIError) Error() string {
	return e.Message
}

func NewAPIError(status int, code ErrorCode, message string) *APIError {
	return &APIError{
		Status:  status,
		Code:    code,
		Message: message,
	}
}

func NewAPIErrorWithSource(status int, code ErrorCode, message, source string) *APIError {
	return &APIError{
		Status:  status,
		Code:    code,
		Message: message,
		Source:  source,
	}
}

func GenerateRequestID() string {
	b := make([]byte, 8)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

// SendAPIError sends sanitized JSON error according to docs/api-v1.md.
func SendAPIError(c fiber.Ctx, err error) error {
	reqID := c.Get("X-Request-Id")
	if reqID == "" {
		reqID = GenerateRequestID()
	}

	var apiErr *APIError
	if errors.As(err, &apiErr) {
		status := apiErr.Status
		if status == 0 {
			status = http.StatusInternalServerError
		}
		c.Set("Content-Type", "application/json")
		c.Set("Cache-Control", "no-store")
		return c.Status(status).JSON(APIErrorResponse{
			Error: ErrorDetail{
				Code:      apiErr.Code,
				Message:   apiErr.Message,
				RequestID: reqID,
				Source:    apiErr.Source,
			},
		})
	}

	var fErr *fiber.Error
	if errors.As(err, &fErr) {
		code := ErrCodeInternal
		if fErr.Code == fiber.StatusNotFound {
			code = ErrCodeNotFound
		} else if fErr.Code == fiber.StatusBadRequest {
			code = ErrCodeInvalidRequest
		}
		c.Set("Content-Type", "application/json")
		c.Set("Cache-Control", "no-store")
		return c.Status(fErr.Code).JSON(APIErrorResponse{
			Error: ErrorDetail{
				Code:      code,
				Message:   fErr.Message,
				RequestID: reqID,
			},
		})
	}

	// Default fallback to 500 INTERNAL without leaking raw error
	c.Set("Content-Type", "application/json")
	c.Set("Cache-Control", "no-store")
	return c.Status(http.StatusInternalServerError).JSON(APIErrorResponse{
		Error: ErrorDetail{
			Code:      ErrCodeInternal,
			Message:   "Internal server error",
			RequestID: reqID,
		},
	})
}

// SanitizeK8sError translates client-go / transport errors to safe APIErrors.
func SanitizeK8sError(err error) *APIError {
	if err == nil {
		return nil
	}

	var public *APIError
	if errors.As(err, &public) {
		return public
	}

	// 1. Precise TLS errors using errors.As
	var hostnameErr x509.HostnameError
	var unknownAuthErr x509.UnknownAuthorityError
	var certInvalidErr x509.CertificateInvalidError
	var certVerifErr *tls.CertificateVerificationError

	if errors.As(err, &hostnameErr) ||
		errors.As(err, &unknownAuthErr) ||
		errors.As(err, &certInvalidErr) ||
		errors.As(err, &certVerifErr) {
		return NewAPIError(http.StatusBadGateway, ErrCodeTLSError, "TLS certificate verification failed")
	}

	// 2. Network unreachable / refused / DNS errors using errors.As
	var opErr *net.OpError
	if errors.As(err, &opErr) {
		var syscallErr syscall.Errno
		if errors.As(opErr.Err, &syscallErr) && (syscallErr == syscall.ECONNREFUSED || syscallErr == syscall.ENETUNREACH || syscallErr == syscall.ETIMEDOUT) {
			return NewAPIError(http.StatusBadGateway, ErrCodeUnreachable, "Kubernetes API server is unreachable")
		}
	}
	var dnsErr *net.DNSError
	if errors.As(err, &dnsErr) {
		return NewAPIError(http.StatusBadGateway, ErrCodeUnreachable, "Kubernetes API server is unreachable")
	}

	// 3. Kubernetes status errors using errors.As
	var statusErr *apierrors.StatusError
	if errors.As(err, &statusErr) {
		switch statusErr.Status().Code {
		case http.StatusUnauthorized:
			return NewAPIError(http.StatusUnauthorized, ErrCodeUnauthorized, "Kubernetes authentication failed")
		case http.StatusForbidden:
			return NewAPIErrorWithSource(http.StatusForbidden, ErrCodeForbidden, "Forbidden: insufficient permissions", ErrorSourceKubernetes)
		case http.StatusNotFound:
			return NewAPIError(http.StatusNotFound, ErrCodeNotFound, "Resource not found")
		}
	}

	// 4. Safe fallback string checks
	msg := strings.ToLower(err.Error())
	if strings.Contains(msg, "certificate is valid for") ||
		strings.Contains(msg, "x509:") ||
		strings.Contains(msg, "tls: bad certificate") ||
		strings.Contains(msg, "certificate verify failed") ||
		strings.Contains(msg, "cannot validate certificate") {
		return NewAPIError(http.StatusBadGateway, ErrCodeTLSError, "TLS certificate verification failed")
	}

	if strings.Contains(msg, "connection refused") ||
		strings.Contains(msg, "no such host") ||
		strings.Contains(msg, "dial tcp") ||
		strings.Contains(msg, "i/o timeout") ||
		strings.Contains(msg, "network is unreachable") {
		return NewAPIError(http.StatusBadGateway, ErrCodeUnreachable, "Kubernetes API server is unreachable")
	}

	if strings.Contains(msg, "unauthorized") || strings.Contains(msg, "401") {
		return NewAPIError(http.StatusUnauthorized, ErrCodeUnauthorized, "Kubernetes authentication failed")
	}

	if strings.Contains(msg, "forbidden") || strings.Contains(msg, "403") {
		return NewAPIError(http.StatusForbidden, ErrCodeForbidden, "Forbidden: insufficient permissions")
	}

	if strings.Contains(msg, "notfound") || strings.Contains(msg, "not found") || strings.Contains(msg, "404") {
		return NewAPIError(http.StatusNotFound, ErrCodeNotFound, "Resource not found")
	}

	return NewAPIError(http.StatusInternalServerError, ErrCodeInternal, "Kubernetes API request failed")
}
