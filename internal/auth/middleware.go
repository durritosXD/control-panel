package auth

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"net"
	"net/http"
	"strings"
	"time"

	"github.com/shanmugakrishnan/vpspanel/internal/store"
)

const (
	SessionCookieName = "vpspanel_session"
	CSRFHeaderName    = "X-CSRF-Token"
	CSRFFormField     = "csrf_token"
)

type ctxKey string

const sessionCtxKey ctxKey = "session"

// Manager handles session cookies, CSRF validation, and rate limiting.
type Manager struct {
	Store        *store.Store
	CookieSecure bool
	TrustProxy   bool
	SessionTTL   time.Duration
	Limiter      *RateLimiter
}

// NewManager creates an auth Manager.
func NewManager(st *store.Store, cookieSecure, trustProxy bool, sessionTTL time.Duration) *Manager {
	return &Manager{
		Store:        st,
		CookieSecure: cookieSecure,
		TrustProxy:   trustProxy,
		SessionTTL:   sessionTTL,
		Limiter:      NewRateLimiter(5, 5*time.Minute, 5*time.Minute),
	}
}

// HashToken hashes a raw session token before storing or querying SQLite.
func HashToken(raw string) string {
	sum := sha256.Sum256([]byte(raw))
	return hex.EncodeToString(sum[:])
}

// CreateSession issues a new random session cookie and paired CSRF token.
func (m *Manager) CreateSession(w http.ResponseWriter, r *http.Request, userID int64) (*store.Session, error) {
	rawToken, err := RandomToken(32)
	if err != nil {
		return nil, err
	}
	csrfToken, err := RandomToken(24)
	if err != nil {
		return nil, err
	}
	expiresAt := time.Now().UTC().Add(m.SessionTTL)
	tokenHash := HashToken(rawToken)
	ip := m.ClientIP(r)

	if err := m.Store.CreateSession(tokenHash, userID, csrfToken, ip, expiresAt); err != nil {
		return nil, err
	}

	http.SetCookie(w, &http.Cookie{
		Name:     SessionCookieName,
		Value:    rawToken,
		Path:     "/",
		Expires:  expiresAt,
		MaxAge:   int(m.SessionTTL.Seconds()),
		HttpOnly: true,
		Secure:   m.CookieSecure,
		SameSite: http.SameSiteStrictMode,
	})

	return m.Store.GetSession(tokenHash)
}

// ClearSession removes the session from SQLite and clears the browser cookie.
func (m *Manager) ClearSession(w http.ResponseWriter, r *http.Request) {
	if c, err := r.Cookie(SessionCookieName); err == nil && c.Value != "" {
		_ = m.Store.DeleteSession(HashToken(c.Value))
	}
	http.SetCookie(w, &http.Cookie{
		Name:     SessionCookieName,
		Value:    "",
		Path:     "/",
		Expires:  time.Unix(0, 0),
		MaxAge:   -1,
		HttpOnly: true,
		Secure:   m.CookieSecure,
		SameSite: http.SameSiteStrictMode,
	})
}

// CurrentSession looks up the active session from the request cookie.
func (m *Manager) CurrentSession(r *http.Request) *store.Session {
	c, err := r.Cookie(SessionCookieName)
	if err != nil || c.Value == "" {
		return nil
	}
	sess, err := m.Store.GetSession(HashToken(c.Value))
	if err != nil {
		return nil
	}
	return sess
}

// SessionFromContext returns the authenticated session injected by RequireAuth.
func SessionFromContext(ctx context.Context) *store.Session {
	s, _ := ctx.Value(sessionCtxKey).(*store.Session)
	return s
}

// RequireAuth redirects unauthenticated requests to /login (or returns 401 for HTMX/SSE).
func (m *Manager) RequireAuth(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		sess := m.CurrentSession(r)
		if sess == nil {
			if r.Header.Get("HX-Request") == "true" {
				w.Header().Set("HX-Redirect", "/login")
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			if strings.HasPrefix(r.URL.Path, "/api/") {
				http.Error(w, "unauthorized", http.StatusUnauthorized)
				return
			}
			http.Redirect(w, r, "/login", http.StatusSeeOther)
			return
		}
		ctx := context.WithValue(r.Context(), sessionCtxKey, sess)
		next(w, r.WithContext(ctx))
	}
}

// RequireCSRF validates the synchronizer token on state-changing requests.
func (m *Manager) RequireCSRF(next http.HandlerFunc) http.HandlerFunc {
	return m.RequireAuth(func(w http.ResponseWriter, r *http.Request) {
		sess := SessionFromContext(r.Context())
		if r.Method == http.MethodPost || r.Method == http.MethodPut || r.Method == http.MethodDelete || r.Method == http.MethodPatch {
			token := strings.TrimSpace(r.Header.Get(CSRFHeaderName))
			if token == "" {
				_ = r.ParseForm()
				token = strings.TrimSpace(r.FormValue(CSRFFormField))
			}
			if token == "" || subtle.ConstantTimeCompare([]byte(token), []byte(sess.CSRFToken)) != 1 {
				http.Error(w, "invalid or missing CSRF token", http.StatusForbidden)
				return
			}
		}
		next(w, r)
	})
}

// ClientIP returns the client IP address, honoring X-Forwarded-For only when behind a trusted proxy.
func (m *Manager) ClientIP(r *http.Request) string {
	if m.TrustProxy {
		if xff := r.Header.Get("X-Forwarded-For"); xff != "" {
			first := strings.TrimSpace(strings.Split(xff, ",")[0])
			if first != "" {
				return first
			}
		}
		if xri := strings.TrimSpace(r.Header.Get("X-Real-IP")); xri != "" {
			return xri
		}
	}
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}

// SecurityHeaders adds hardened HTTP response headers to every response.
func SecurityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("X-Frame-Options", "DENY")
		w.Header().Set("Referrer-Policy", "same-origin")
		w.Header().Set("Permissions-Policy", "camera=(), microphone=(), geolocation=()")
		w.Header().Set("Content-Security-Policy",
			"default-src 'self'; script-src 'self'; style-src 'self' 'unsafe-inline'; img-src 'self' data:; connect-src 'self'; frame-ancestors 'none'; base-uri 'self'; form-action 'self'")
		next.ServeHTTP(w, r)
	})
}
