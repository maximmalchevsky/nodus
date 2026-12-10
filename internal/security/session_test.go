package security

import (
	"testing"
	"time"
)

func TestSessionManager(t *testing.T) {
	sm := NewSessionManager(10 * time.Minute)
	defer sm.Close()

	sess := sm.CreateSession()
	if sess.ID == "" || sess.CSRFToken == "" {
		t.Fatalf("Expected non-empty session ID and CSRF token")
	}

	fetched, ok := sm.GetSession(sess.ID)
	if !ok || fetched.ID != sess.ID {
		t.Fatalf("Expected to find session")
	}

	if !sm.ValidateCSRF(sess.ID, sess.CSRFToken) {
		t.Fatalf("Expected CSRF validation to succeed")
	}

	if sm.ValidateCSRF(sess.ID, "invalid-token") {
		t.Fatalf("Expected CSRF validation to fail with wrong token")
	}

	if sm.ValidateCSRF("non-existent-id", sess.CSRFToken) {
		t.Fatalf("Expected CSRF validation to fail with non-existent session")
	}
}

func TestOriginAllowed(t *testing.T) {
	sg := NewSecurityGuard(GuardConfig{
		AllowedOrigins: []string{"http://localhost:5173", "http://127.0.0.1:8080"},
	})

	if !sg.IsOriginAllowed("http://localhost:5173") {
		t.Errorf("Expected localhost:5173 to be allowed")
	}
	if !sg.IsOriginAllowed("http://127.0.0.1:8080") {
		t.Errorf("Expected 127.0.0.1:8080 to be allowed")
	}
	if sg.IsOriginAllowed("http://malicious.test") {
		t.Errorf("Expected malicious.test to be rejected")
	}
	if sg.IsOriginAllowed("http://localhost:3000") {
		t.Errorf("Expected localhost:3000 to be rejected")
	}
	if sg.IsOriginAllowed("") {
		t.Errorf("Expected empty origin to be rejected by strict IsOriginAllowed")
	}
}
