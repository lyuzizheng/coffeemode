//go:build integration

package integration

import (
	"net/http"
	"net/http/httptest"
	"sync"

	"coffeemode-api/integration/turnstile"
)

// TurnstileStub is an in-memory HTTP stand-in for Cloudflare Turnstile siteverify.
type TurnstileStub struct {
	server *httptest.Server

	mu         sync.Mutex
	Allow      bool
	Action     string
	Hostname   string
	StatusCode int
	Calls      int
	LastToken  string
}

// NewTurnstileStub starts a local httptest.Server emulating Turnstile siteverify.
func NewTurnstileStub() *TurnstileStub {
	s := &TurnstileStub{
		Allow:      true,
		Action:     turnstile.ActionPlacesResolve,
		Hostname:   "127.0.0.1",
		StatusCode: http.StatusOK,
	}
	s.server = httptest.NewServer(http.HandlerFunc(s.serveHTTP))
	return s
}

// URL returns the stub server's URL.
func (s *TurnstileStub) URL() string { return s.server.URL }

// Close shuts down the stub server.
func (s *TurnstileStub) Close() { s.server.Close() }

// Configure updates stub response behavior.
func (s *TurnstileStub) Configure(allow bool, action, hostname string, statusCode int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.Allow = allow
	if action != "" {
		s.Action = action
	}
	if hostname != "" {
		s.Hostname = hostname
	}
	if statusCode == 0 {
		statusCode = http.StatusOK
	}
	s.StatusCode = statusCode
}

// Reset restores default allow behavior and clears counters.
func (s *TurnstileStub) Reset() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.Allow = true
	s.Action = turnstile.ActionPlacesResolve
	s.Hostname = "127.0.0.1"
	s.StatusCode = http.StatusOK
	s.Calls = 0
	s.LastToken = ""
}

func (s *TurnstileStub) serveHTTP(w http.ResponseWriter, r *http.Request) {
	_ = r.ParseForm()
	s.mu.Lock()
	s.Calls++
	s.LastToken = r.FormValue("response")
	allow := s.Allow
	action := s.Action
	hostname := s.Hostname
	statusCode := s.StatusCode
	s.mu.Unlock()

	if statusCode != http.StatusOK {
		w.WriteHeader(statusCode)
		return
	}
	writeStubJSON(w, http.StatusOK, map[string]any{
		"success":  allow,
		"action":   action,
		"hostname": hostname,
	})
}
