package desktop

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
)

const sessionCookieName = "lr_ui_session"

// IsLoopbackListen returns true if addr binds strictly to a loopback host.
func IsLoopbackListen(addr string) bool {
	host, _, err := net.SplitHostPort(strings.TrimSpace(addr))
	if err != nil {
		host = strings.TrimSpace(addr)
	}
	host = strings.Trim(host, "[]")
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// IsLoopbackRemote returns true if r.RemoteAddr originates from loopback.
func IsLoopbackRemote(remoteAddr string) bool {
	host, _, err := net.SplitHostPort(strings.TrimSpace(remoteAddr))
	if err != nil {
		host = strings.TrimSpace(remoteAddr)
	}
	host = strings.Trim(host, "[]")
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// AuthManager enforces session authentication when accessToken is set.
type AuthManager struct {
	accessToken string
	mu          sync.RWMutex
	sessions    map[string]time.Time
}

// NewAuthManager creates an AuthManager; an empty accessToken disables login gating.
func NewAuthManager(accessToken string) *AuthManager {
	return &AuthManager{
		accessToken: strings.TrimSpace(accessToken),
		sessions:    make(map[string]time.Time),
	}
}

// AuthRequired reports whether callers must authenticate.
func (a *AuthManager) AuthRequired() bool {
	return a.accessToken != ""
}

// VerifyToken checks a candidate access token in constant time.
func (a *AuthManager) VerifyToken(candidate string) bool {
	if a.accessToken == "" {
		return true
	}
	candidate = strings.TrimSpace(candidate)
	if len(candidate) != len(a.accessToken) {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(candidate), []byte(a.accessToken)) == 1
}

// CreateSession issues a new random session ID and stores it in memory.
func (a *AuthManager) CreateSession() (string, error) {
	var raw [32]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", err
	}
	sid := hex.EncodeToString(raw[:])
	a.mu.Lock()
	a.sessions[sid] = time.Now().Add(24 * time.Hour)
	a.mu.Unlock()
	return sid, nil
}

// DeleteSession invalidates a session cookie token.
func (a *AuthManager) DeleteSession(sid string) {
	if sid == "" {
		return
	}
	a.mu.Lock()
	delete(a.sessions, sid)
	a.mu.Unlock()
}

// IsAuthenticated checks whether the HTTP request carries a valid session cookie or Bearer token.
func (a *AuthManager) IsAuthenticated(r *http.Request) bool {
	if !a.AuthRequired() {
		return true
	}
	if auth := strings.TrimSpace(r.Header.Get("Authorization")); strings.HasPrefix(auth, "Bearer ") {
		if a.VerifyToken(strings.TrimPrefix(auth, "Bearer ")) {
			return true
		}
	}
	c, err := r.Cookie(sessionCookieName)
	if err != nil || c.Value == "" {
		return false
	}
	a.mu.RLock()
	exp, ok := a.sessions[c.Value]
	a.mu.RUnlock()
	if !ok {
		return false
	}
	if time.Now().After(exp) {
		a.DeleteSession(c.Value)
		return false
	}
	return true
}

// Middleware enforces CSRF Origin checks on mutating API calls and auth on protected API routes.
func (a *AuthManager) Middleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path := r.URL.Path
		if strings.HasPrefix(path, "/api/") {
			if r.Method == http.MethodPost || r.Method == http.MethodPut || r.Method == http.MethodDelete {
				if origin := strings.TrimSpace(r.Header.Get("Origin")); origin != "" {
					u, err := url.Parse(origin)
					if err != nil || !strings.EqualFold(u.Host, r.Host) {
						writeJSONError(w, http.StatusForbidden, "cross-origin request rejected")
						return
					}
				}
			}
			if path != "/api/state" && path != "/api/auth/login" && path != "/api/auth/logout" {
				if !a.IsAuthenticated(r) {
					writeJSONError(w, http.StatusUnauthorized, "authentication required")
					return
				}
			}
		}
		next.ServeHTTP(w, r)
	})
}

// GenerateRandomToken creates a 16-byte hex access token for non-loopback web mode.
func GenerateRandomToken() (string, error) {
	var raw [16]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", err
	}
	return hex.EncodeToString(raw[:]), nil
}
