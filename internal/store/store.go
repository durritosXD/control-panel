package store

import (
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"time"

	_ "modernc.org/sqlite"
)

// User represents an admin account.
type User struct {
	ID           int64
	Username     string
	PasswordHash string
	CreatedAt    time.Time
}

// Session represents an authenticated browser session.
type Session struct {
	TokenHash string
	UserID    int64
	Username  string
	CSRFToken string
	IP        string
	ExpiresAt time.Time
	CreatedAt time.Time
}

// AuditLog records administrative actions for visibility and debugging.
type AuditLog struct {
	ID        int64
	Username  string
	Action    string
	Target    string
	Detail    string
	IP        string
	CreatedAt time.Time
}

// Store wraps the pure-Go SQLite database.
type Store struct {
	db *sql.DB
}

// Open initializes the SQLite database file and applies schema migrations.
func Open(dbPath string) (*Store, error) {
	if err := os.MkdirAll(filepath.Dir(dbPath), 0o700); err != nil {
		return nil, fmt.Errorf("create data dir: %w", err)
	}

	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		return nil, fmt.Errorf("open sqlite: %w", err)
	}
	db.SetMaxOpenConns(1)

	pragmas := []string{
		"PRAGMA journal_mode=WAL;",
		"PRAGMA foreign_keys=ON;",
		"PRAGMA busy_timeout=5000;",
	}
	for _, p := range pragmas {
		if _, err := db.Exec(p); err != nil {
			_ = db.Close()
			return nil, fmt.Errorf("apply pragma %q: %w", p, err)
		}
	}

	s := &Store{db: db}
	if err := s.migrate(); err != nil {
		_ = db.Close()
		return nil, err
	}
	return s, nil
}

// Close closes the underlying database connection.
func (s *Store) Close() error {
	return s.db.Close()
}

func (s *Store) migrate() error {
	const schema = `
CREATE TABLE IF NOT EXISTS users (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	username TEXT NOT NULL UNIQUE,
	password_hash TEXT NOT NULL,
	created_at INTEGER NOT NULL
);

CREATE TABLE IF NOT EXISTS sessions (
	token_hash TEXT PRIMARY KEY,
	user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
	csrf_token TEXT NOT NULL,
	ip TEXT NOT NULL DEFAULT '',
	expires_at INTEGER NOT NULL,
	created_at INTEGER NOT NULL
);

CREATE INDEX IF NOT EXISTS idx_sessions_expires_at ON sessions(expires_at);

CREATE TABLE IF NOT EXISTS audit_logs (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	username TEXT NOT NULL,
	action TEXT NOT NULL,
	target TEXT NOT NULL DEFAULT '',
	detail TEXT NOT NULL DEFAULT '',
	ip TEXT NOT NULL DEFAULT '',
	created_at INTEGER NOT NULL
);

CREATE INDEX IF NOT EXISTS idx_audit_logs_created_at ON audit_logs(created_at DESC);
`
	if _, err := s.db.Exec(schema); err != nil {
		return fmt.Errorf("migrate schema: %w", err)
	}
	return nil
}

// HasAnyUser reports whether at least one user account exists.
func (s *Store) HasAnyUser() (bool, error) {
	var count int
	if err := s.db.QueryRow("SELECT COUNT(*) FROM users").Scan(&count); err != nil {
		return false, err
	}
	return count > 0, nil
}

// CreateUser inserts a new admin user.
func (s *Store) CreateUser(username, passwordHash string) (*User, error) {
	now := time.Now().UTC()
	res, err := s.db.Exec(
		"INSERT INTO users (username, password_hash, created_at) VALUES (?, ?, ?)",
		username, passwordHash, now.Unix(),
	)
	if err != nil {
		return nil, err
	}
	id, _ := res.LastInsertId()
	return &User{
		ID:           id,
		Username:     username,
		PasswordHash: passwordHash,
		CreatedAt:    now,
	}, nil
}

// GetUserByUsername retrieves a user by username.
func (s *Store) GetUserByUsername(username string) (*User, error) {
	var u User
	var createdUnix int64
	err := s.db.QueryRow(
		"SELECT id, username, password_hash, created_at FROM users WHERE username = ?",
		username,
	).Scan(&u.ID, &u.Username, &u.PasswordHash, &createdUnix)
	if err != nil {
		return nil, err
	}
	u.CreatedAt = time.Unix(createdUnix, 0).UTC()
	return &u, nil
}

// CreateSession stores a hashed session token and its paired CSRF token.
func (s *Store) CreateSession(tokenHash string, userID int64, csrfToken, ip string, expiresAt time.Time) error {
	now := time.Now().UTC().Unix()
	_, err := s.db.Exec(
		"INSERT INTO sessions (token_hash, user_id, csrf_token, ip, expires_at, created_at) VALUES (?, ?, ?, ?, ?, ?)",
		tokenHash, userID, csrfToken, ip, expiresAt.UTC().Unix(), now,
	)
	return err
}

// GetSession retrieves a valid (non-expired) session by its hashed token.
func (s *Store) GetSession(tokenHash string) (*Session, error) {
	var sess Session
	var expUnix, createdUnix int64
	err := s.db.QueryRow(`
		SELECT s.token_hash, s.user_id, u.username, s.csrf_token, s.ip, s.expires_at, s.created_at
		FROM sessions s
		JOIN users u ON u.id = s.user_id
		WHERE s.token_hash = ? AND s.expires_at > ?
	`, tokenHash, time.Now().UTC().Unix()).Scan(
		&sess.TokenHash, &sess.UserID, &sess.Username, &sess.CSRFToken, &sess.IP, &expUnix, &createdUnix,
	)
	if err != nil {
		return nil, err
	}
	sess.ExpiresAt = time.Unix(expUnix, 0).UTC()
	sess.CreatedAt = time.Unix(createdUnix, 0).UTC()
	return &sess, nil
}

// DeleteSession removes a session token (logout).
func (s *Store) DeleteSession(tokenHash string) error {
	_, err := s.db.Exec("DELETE FROM sessions WHERE token_hash = ?", tokenHash)
	return err
}

// PruneExpiredSessions deletes expired sessions.
func (s *Store) PruneExpiredSessions() error {
	_, err := s.db.Exec("DELETE FROM sessions WHERE expires_at <= ?", time.Now().UTC().Unix())
	return err
}

// LogAudit appends an audit entry.
func (s *Store) LogAudit(username, action, target, detail, ip string) {
	_, _ = s.db.Exec(
		"INSERT INTO audit_logs (username, action, target, detail, ip, created_at) VALUES (?, ?, ?, ?, ?, ?)",
		username, action, target, detail, ip, time.Now().UTC().Unix(),
	)
}

// ListAuditLogs returns the most recent audit entries.
func (s *Store) ListAuditLogs(limit int) ([]AuditLog, error) {
	if limit <= 0 || limit > 500 {
		limit = 100
	}
	rows, err := s.db.Query(
		"SELECT id, username, action, target, detail, ip, created_at FROM audit_logs ORDER BY created_at DESC, id DESC LIMIT ?",
		limit,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var logs []AuditLog
	for rows.Next() {
		var l AuditLog
		var createdUnix int64
		if err := rows.Scan(&l.ID, &l.Username, &l.Action, &l.Target, &l.Detail, &l.IP, &createdUnix); err != nil {
			return nil, err
		}
		l.CreatedAt = time.Unix(createdUnix, 0).UTC()
		logs = append(logs, l)
	}
	return logs, rows.Err()
}
