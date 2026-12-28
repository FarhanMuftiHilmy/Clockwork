// Package users manages the people who sign in to the web UI: their accounts,
// their memberships of applications, and their sessions.
//
// A user never owns tasks. They reach an application's data through a
// membership with a role, so the applications remain the isolation boundary.
// The operator (the admin token) is not a user.
package users

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base32"
	"errors"
	"fmt"
	"log/slog"
	"regexp"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/farhan-hilmy/clockwork/internal/ids"
	"github.com/farhan-hilmy/clockwork/internal/metrics"
)

// Status says whether a user may do anything. Only active users may.
type Status string

// User statuses.
const (
	Pending  Status = "pending"  // waiting for the operator's approval
	Active   Status = "active"   // may use their applications
	Rejected Status = "rejected" // the operator said no; kept so they cannot ask again
	Disabled Status = "disabled" // was active; the operator switched them off
)

// ValidStatus reports whether s is a user status.
func ValidStatus(s Status) bool {
	return s == Pending || s == Active || s == Rejected || s == Disabled
}

// Role is what a member may do in an application.
type Role string

// Roles, from least to most.
const (
	Viewer Role = "viewer"
	Editor Role = "editor"
	Owner  Role = "owner"
)

// ValidRole reports whether r is a role.
func ValidRole(r Role) bool { return r == Viewer || r == Editor || r == Owner }

// User is a person who has signed in.
type User struct {
	ID          string     `json:"id"`
	Provider    string     `json:"provider"`
	Email       string     `json:"email"`
	Name        string     `json:"name"`
	Status      Status     `json:"status"`
	CreatedAt   time.Time  `json:"created_at"`
	UpdatedAt   time.Time  `json:"updated_at"`
	LastLoginAt *time.Time `json:"last_login_at"`
}

// Membership is one application a user belongs to.
type Membership struct {
	ApplicationID      string `json:"application_id"`
	ApplicationName    string `json:"application_name"`
	ApplicationEnabled bool   `json:"application_enabled"`
	Role               Role   `json:"role"`
}

// Member is one user of an application.
type Member struct {
	UserID    string    `json:"user_id"`
	Name      string    `json:"name"`
	Email     string    `json:"email"`
	Provider  string    `json:"provider"`
	Role      Role      `json:"role"`
	CreatedAt time.Time `json:"created_at"`
}

// Errors returned by the service.
var (
	ErrNotFound       = errors.New("user not found")
	ErrMemberNotFound = errors.New("the application has no such member")
	ErrLastOwner      = errors.New("an application needs at least one owner; make someone else an owner first")
	ErrState          = errors.New("the user's current status does not allow this")
	ErrNoSession      = errors.New("not signed in, or the session has expired")
	ErrRole           = errors.New("role must be owner, editor or viewer")
)

const (
	// SessionIdle ends a session that has not been used for this long.
	SessionIdle = 7 * 24 * time.Hour
	// SessionMax ends a session this long after signing in, however busy.
	SessionMax = 30 * 24 * time.Hour
	// PendingMax is how long an account request waits for a decision.
	PendingMax = 30 * 24 * time.Hour

	sessionPrefix = "cws_"
)

// Options configures a Service.
type Options struct {
	// Now is an injectable clock for tests. Defaults to time.Now.
	Now     func() time.Time
	Metrics *metrics.Metrics
	Logger  *slog.Logger
}

// Service manages users, memberships and sessions.
type Service struct {
	db *pgxpool.Pool
	o  Options
}

// NewService builds a Service.
func NewService(db *pgxpool.Pool, o Options) *Service {
	if o.Now == nil {
		o.Now = time.Now
	}
	if o.Logger == nil {
		o.Logger = slog.Default()
	}
	return &Service{db: db, o: o}
}

func (s *Service) now() time.Time { return s.o.Now().UTC().Truncate(time.Microsecond) }

const userCols = `u.id, u.provider, u.email, u.name, u.status, u.created_at, u.updated_at, u.last_login_at`

func scanUser(row pgx.Row) (User, error) {
	var u User
	err := row.Scan(&u.ID, &u.Provider, &u.Email, &u.Name, &u.Status, &u.CreatedAt, &u.UpdatedAt, &u.LastLoginAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return User{}, ErrNotFound
	}
	u.CreatedAt, u.UpdatedAt = u.CreatedAt.UTC(), u.UpdatedAt.UTC()
	if u.LastLoginAt != nil {
		t := u.LastLoginAt.UTC()
		u.LastLoginAt = &t
	}
	return u, err
}

// List returns users, newest first; an empty status means all of them.
func (s *Service) List(ctx context.Context, status Status) ([]User, error) {
	rows, err := s.db.Query(ctx, `SELECT `+userCols+` FROM users u WHERE $1::text = '' OR u.status = $1::text ORDER BY u.id DESC`, string(status))
	if err != nil {
		return nil, err
	}
	out, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (User, error) { return scanUser(r) })
	if out == nil {
		out = []User{}
	}
	return out, err
}

// change locks a user, lets fn decide the new status, and stores it. Leaving
// "active" or "pending" ends the user's sessions.
func (s *Service) change(ctx context.Context, id string, fn func(pgx.Tx, User) (Status, error)) (User, error) {
	var out User
	err := pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		u, err := scanUser(tx.QueryRow(ctx, `SELECT `+userCols+` FROM users u WHERE u.id = $1 FOR UPDATE`, id))
		if err != nil {
			return err
		}
		to, err := fn(tx, u)
		if err != nil {
			return err
		}
		if to == u.Status {
			out = u
			return nil
		}
		if to == Rejected || to == Disabled {
			if _, err := tx.Exec(ctx, `DELETE FROM sessions WHERE user_id = $1`, id); err != nil {
				return err
			}
		}
		out, err = scanUser(tx.QueryRow(ctx, `UPDATE users u SET status = $2, updated_at = $3 WHERE u.id = $1 RETURNING `+userCols, id, string(to), s.now()))
		return err
	})
	return out, err
}

// Approve lets a pending or rejected user in and gives them a personal
// application. Approving an active user changes nothing.
func (s *Service) Approve(ctx context.Context, id string) (User, error) {
	return s.change(ctx, id, func(tx pgx.Tx, u User) (Status, error) {
		switch u.Status {
		case Active:
			return Active, nil
		case Pending, Rejected:
			return Active, s.createPersonalApp(ctx, tx, u)
		default:
			return "", ErrState
		}
	})
}

// Reject turns down a pending user. The account is kept, so signing in again
// does not make a new request.
func (s *Service) Reject(ctx context.Context, id string) (User, error) {
	return s.change(ctx, id, func(_ pgx.Tx, u User) (Status, error) {
		if u.Status != Pending && u.Status != Rejected {
			return "", ErrState
		}
		return Rejected, nil
	})
}

// SetEnabled switches an active user off, or a disabled one back on. It is
// not a way around approval: pending and rejected users are refused.
func (s *Service) SetEnabled(ctx context.Context, id string, enabled bool) (User, error) {
	return s.change(ctx, id, func(_ pgx.Tx, u User) (Status, error) {
		if u.Status != Active && u.Status != Disabled {
			return "", ErrState
		}
		if enabled {
			return Active, nil
		}
		return Disabled, nil
	})
}

// Delete removes a user with their sessions and memberships. Their
// applications stay, for the operator to reassign or delete.
func (s *Service) Delete(ctx context.Context, id string) error {
	tag, err := s.db.Exec(ctx, `DELETE FROM users WHERE id = $1`, id)
	if err == nil && tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return err
}

var notSlug = regexp.MustCompile(`[^a-z0-9]+`)

// personalAppName turns a user into a valid application name.
func personalAppName(u User) string {
	local, _, _ := strings.Cut(u.Email, "@")
	for _, from := range []string{u.Name, local} {
		slug := strings.Trim(notSlug.ReplaceAllString(strings.ToLower(from), "-"), "-")
		if len(slug) > 60 {
			slug = strings.TrimRight(slug[:60], "-")
		}
		if slug != "" {
			return slug
		}
	}
	return "personal"
}

func (s *Service) createPersonalApp(ctx context.Context, tx pgx.Tx, u User) error {
	base := personalAppName(u)
	name := base
	for range 5 {
		id := ids.New("app")
		tag, err := tx.Exec(ctx, `INSERT INTO applications (id, name, description, enabled, created_at, updated_at)
			VALUES ($1, $2, 'Personal application', true, $3, $3) ON CONFLICT (name) DO NOTHING`, id, name, s.now())
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 1 {
			_, err = tx.Exec(ctx, `INSERT INTO memberships (application_id, user_id, role, created_at) VALUES ($1, $2, 'owner', $3)`, id, u.ID, s.now())
			return err
		}
		name = base + "-" + randomText()[:6]
	}
	return fmt.Errorf("no free application name for %q", base)
}

// Members lists an application's members, in the order they joined.
func (s *Service) Members(ctx context.Context, appID string) ([]Member, error) {
	rows, err := s.db.Query(ctx, `SELECT u.id, u.name, u.email, u.provider, m.role, m.created_at
		FROM memberships m JOIN users u ON u.id = m.user_id WHERE m.application_id = $1 ORDER BY m.created_at, u.id`, appID)
	if err != nil {
		return nil, err
	}
	out, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (Member, error) {
		var m Member
		err := r.Scan(&m.UserID, &m.Name, &m.Email, &m.Provider, &m.Role, &m.CreatedAt)
		m.CreatedAt = m.CreatedAt.UTC()
		return m, err
	})
	if out == nil {
		out = []Member{}
	}
	return out, err
}

// SetRole changes a member's role.
func (s *Service) SetRole(ctx context.Context, appID, userID string, role Role) error {
	if !ValidRole(role) {
		return ErrRole
	}
	return s.changeMember(ctx, appID, userID, role == Owner, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `UPDATE memberships SET role = $3 WHERE application_id = $1 AND user_id = $2`, appID, userID, string(role))
		return err
	})
}

// RemoveMember ends a membership. It takes effect on the user's next request.
func (s *Service) RemoveMember(ctx context.Context, appID, userID string) error {
	return s.changeMember(ctx, appID, userID, false, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `DELETE FROM memberships WHERE application_id = $1 AND user_id = $2`, appID, userID)
		return err
	})
}

// changeMember runs fn unless it would leave the application without an owner.
// The application row lock serialises changes, so two owners cannot demote
// each other at once.
func (s *Service) changeMember(ctx context.Context, appID, userID string, staysOwner bool, fn func(pgx.Tx) error) error {
	return pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `SELECT 1 FROM applications WHERE id = $1 FOR UPDATE`, appID); err != nil {
			return err
		}
		var role Role
		var owners int
		err := tx.QueryRow(ctx, `SELECT m.role, (SELECT count(*) FROM memberships o WHERE o.application_id = m.application_id AND o.role = 'owner')
			FROM memberships m WHERE m.application_id = $1 AND m.user_id = $2`, appID, userID).Scan(&role, &owners)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrMemberNotFound
		}
		if err != nil {
			return err
		}
		if role == Owner && !staysOwner && owners == 1 {
			return ErrLastOwner
		}
		return fn(tx)
	})
}

// StartSession signs a user in and returns the secret for their cookie. Only
// its hash is stored.
func (s *Service) StartSession(ctx context.Context, userID string) (string, error) {
	secret, now := sessionPrefix+randomText(), s.now()
	_, err := s.db.Exec(ctx, `INSERT INTO sessions (token_hash, user_id, created_at, last_seen_at, expires_at) VALUES ($1, $2, $3, $3, $4)`,
		hash(secret), userID, now, now.Add(SessionMax))
	return secret, err
}

// Authenticate resolves a session secret to its user and their memberships.
// Both are read on every request, so removing a member or disabling a user
// takes effect at once. A pending user is returned too; the caller must check
// Status before allowing anything.
func (s *Service) Authenticate(ctx context.Context, secret string) (User, []Membership, error) {
	if !strings.HasPrefix(secret, sessionPrefix) || len(secret) > 200 {
		return User{}, nil, ErrNoSession
	}
	now := s.now()
	u, err := scanUser(s.db.QueryRow(ctx, `SELECT `+userCols+` FROM sessions s JOIN users u ON u.id = s.user_id
		WHERE s.token_hash = $1 AND s.expires_at > $2 AND s.last_seen_at > $3 AND u.status IN ('pending', 'active')`,
		hash(secret), now, now.Add(-SessionIdle)))
	if errors.Is(err, ErrNotFound) {
		return User{}, nil, ErrNoSession
	}
	if err != nil {
		return User{}, nil, err
	}
	rows, err := s.db.Query(ctx, `SELECT a.id, a.name, a.enabled, m.role FROM memberships m JOIN applications a ON a.id = m.application_id
		WHERE m.user_id = $1 ORDER BY a.name`, u.ID)
	if err != nil {
		return User{}, nil, err
	}
	ms, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (Membership, error) {
		var m Membership
		return m, r.Scan(&m.ApplicationID, &m.ApplicationName, &m.ApplicationEnabled, &m.Role)
	})
	if err != nil {
		return User{}, nil, err
	}
	if ms == nil {
		ms = []Membership{}
	}
	// Best effort, and at most one write a minute: a failed update must not fail the request.
	_, _ = s.db.Exec(ctx, `UPDATE sessions SET last_seen_at = $2::timestamptz WHERE token_hash = $1 AND last_seen_at < $3::timestamptz`,
		hash(secret), now, now.Add(-time.Minute))
	return u, ms, nil
}

// EndSession signs out one session. An unknown one is not an error.
func (s *Service) EndSession(ctx context.Context, secret string) error {
	_, err := s.db.Exec(ctx, `DELETE FROM sessions WHERE token_hash = $1`, hash(secret))
	return err
}

// Sweep deletes expired sessions and invitations, and account requests nobody
// decided on. It is separate from CLOCKWORK_RETENTION, which may be off.
func (s *Service) Sweep(ctx context.Context) error {
	now := s.now()
	if _, err := s.db.Exec(ctx, `DELETE FROM sessions WHERE expires_at <= $1 OR last_seen_at <= $2`, now, now.Add(-SessionIdle)); err != nil {
		return fmt.Errorf("delete sessions: %w", err)
	}
	if _, err := s.db.Exec(ctx, `DELETE FROM invitations WHERE expires_at <= $1`, now); err != nil {
		return fmt.Errorf("delete invitations: %w", err)
	}
	if _, err := s.db.Exec(ctx, `DELETE FROM users WHERE status = 'pending' AND created_at <= $1`, now.Add(-PendingMax)); err != nil {
		return fmt.Errorf("delete pending users: %w", err)
	}
	return nil
}

// Run sweeps at startup and then every hour until ctx is canceled.
func (s *Service) Run(ctx context.Context) {
	t := time.NewTicker(time.Hour)
	defer t.Stop()
	for {
		if err := s.Sweep(ctx); err != nil && ctx.Err() == nil {
			s.o.Logger.Error("user sweep failed", "err", err)
			s.o.Metrics.BackgroundError("users")
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

func hash(secret string) []byte {
	sum := sha256.Sum256([]byte(secret))
	return sum[:]
}

var encoding = base32.NewEncoding("abcdefghijklmnopqrstuvwxyz234567").WithPadding(base32.NoPadding)

// randomText is 256 random bits.
func randomText() string {
	b := make([]byte, 32)
	_, _ = rand.Read(b) // crypto/rand.Read never fails on supported platforms
	return encoding.EncodeToString(b)
}
