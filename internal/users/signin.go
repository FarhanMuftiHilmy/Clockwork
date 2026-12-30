package users

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/farhan-hilmy/clockwork/internal/ids"
)

// Signup decides what happens to a new person without an invitation.
type Signup string

// Signup modes.
const (
	SignupApproval Signup = "approval" // a pending account, for the operator to decide on
	SignupInvite   Signup = "invite"   // refused; no account is created
	SignupOpen     Signup = "open"     // in at once, with a personal application
)

// Identity is a person as an identity provider knows them.
type Identity struct {
	Provider string
	Subject  string // the provider's stable identifier
	Email    string
	Name     string
}

// Invitation is a link that lets one person in.
type Invitation struct {
	ID            string    `json:"id"`
	ApplicationID *string   `json:"application_id"` // null: to Clockwork, with a personal application
	Role          *Role     `json:"role"`
	InvitedBy     *string   `json:"invited_by"` // null: the operator
	CreatedAt     time.Time `json:"created_at"`
	ExpiresAt     time.Time `json:"expires_at"`
}

// NewInvitation is returned once, when an invitation is created.
type NewInvitation struct {
	Invitation
	Token string `json:"token"`
	URL   string `json:"url,omitempty"` // set by the HTTP layer, which knows the UI's address
}

// Errors of signing in and of invitations.
var (
	ErrRefused            = errors.New("this account may not sign in")
	ErrInviteOnly         = errors.New("a new account needs an invitation")
	ErrTooManyPending     = errors.New("too many accounts are waiting for approval; try again later")
	ErrInvitation         = errors.New("the invitation has been used, revoked or has expired")
	ErrInvitationNotFound = errors.New("invitation not found")
	ErrNoMembers          = errors.New("the default clockwork application cannot have members")
	ErrAppNotFound        = errors.New("application not found")
)

const (
	// MaxPending bounds the accounts waiting for approval, which anyone who can reach the server can create.
	MaxPending = 100
	// InvitationTTL is how long an invitation can be used.
	InvitationTTL = 7 * 24 * time.Hour

	invitationPrefix = "cwi_"
	defaultAppID     = "app_clockwork"
	// newUserLock serialises creating accounts, so the cap on pending ones holds.
	newUserLock = 0x636c6b75 // "clku"
)

// SignIn finds or creates the user behind an identity. The identity alone
// decides who they are: two providers with the same email are two users.
// invitation may be empty; if it is given, it must be valid.
func (s *Service) SignIn(ctx context.Context, id Identity, mode Signup, invitation string) (User, error) {
	id.Email, id.Name = clean(id.Email), clean(id.Name)
	var out User
	err := pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		u, err := findIdentity(ctx, tx, id)
		if errors.Is(err, ErrNotFound) {
			if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock($1)`, newUserLock); err != nil {
				return err
			}
			// Someone may have created it while this transaction waited.
			if u, err = findIdentity(ctx, tx, id); errors.Is(err, ErrNotFound) {
				u, err = s.createUser(ctx, tx, id, mode, invitation != "")
			}
		}
		if err != nil {
			return err
		}
		if u.Status != Active && u.Status != Pending {
			return ErrRefused // not even with an invitation: an owner cannot overrule the operator
		}
		if invitation != "" {
			if u, err = s.accept(ctx, tx, u, invitation); err != nil {
				return err
			}
		}
		out, err = scanUser(tx.QueryRow(ctx, `UPDATE users u SET email = $2, name = $3, last_login_at = $4 WHERE u.id = $1 RETURNING `+userCols,
			u.ID, id.Email, id.Name, s.now()))
		return err
	})
	return out, err
}

func findIdentity(ctx context.Context, tx pgx.Tx, id Identity) (User, error) {
	return scanUser(tx.QueryRow(ctx, `SELECT `+userCols+` FROM users u WHERE u.provider = $1 AND u.subject = $2 FOR UPDATE`, id.Provider, id.Subject))
}

func (s *Service) createUser(ctx context.Context, tx pgx.Tx, id Identity, mode Signup, invited bool) (User, error) {
	status := Pending
	switch {
	case invited: // pending until the invitation is accepted, in this same transaction
	case mode == SignupOpen:
		status = Active
	case mode == SignupApproval:
		var n int
		if err := tx.QueryRow(ctx, `SELECT count(*) FROM users WHERE status = 'pending'`).Scan(&n); err != nil {
			return User{}, err
		}
		if n >= MaxPending {
			return User{}, ErrTooManyPending
		}
	default:
		return User{}, ErrInviteOnly
	}
	u, err := scanUser(tx.QueryRow(ctx, `INSERT INTO users AS u (id, provider, subject, email, name, status, created_at, updated_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $7) RETURNING `+userCols, ids.New("usr"), id.Provider, id.Subject, id.Email, id.Name, string(status), s.now()))
	if err == nil && status == Active {
		err = s.createPersonalApp(ctx, tx, u)
	}
	return u, err
}

// accept uses an invitation up for u, whose row the caller has locked.
//
// An owner's invitation counts only while they are still an active owner, so
// a link they kept is worthless once they are removed or demoted.
func (s *Service) accept(ctx context.Context, tx pgx.Tx, u User, token string) (User, error) {
	if !strings.HasPrefix(token, invitationPrefix) || len(token) > 200 {
		return User{}, ErrInvitation
	}
	var appID *string
	var role *Role
	err := tx.QueryRow(ctx, `UPDATE invitations i SET used_at = $2, used_by = $3
		WHERE i.token_hash = $1 AND i.used_at IS NULL AND i.expires_at > $2 AND (i.invited_by IS NULL OR EXISTS (
			SELECT 1 FROM memberships m JOIN users o ON o.id = m.user_id
			WHERE m.application_id = i.application_id AND m.user_id = i.invited_by AND m.role = 'owner' AND o.status = 'active'))
		RETURNING i.application_id, i.role`, hash(token), s.now(), u.ID).Scan(&appID, &role)
	if errors.Is(err, pgx.ErrNoRows) {
		return User{}, ErrInvitation
	}
	if err != nil {
		return User{}, err
	}
	if appID != nil {
		// Never lowers the role of someone who is already a member.
		_, err = tx.Exec(ctx, `INSERT INTO memberships (application_id, user_id, role, created_at) VALUES ($1, $2, $3, $4)
			ON CONFLICT (application_id, user_id) DO UPDATE SET role = excluded.role
			WHERE array_position(ARRAY['viewer', 'editor', 'owner'], excluded.role) > array_position(ARRAY['viewer', 'editor', 'owner'], memberships.role)`,
			*appID, u.ID, string(*role), s.now())
	} else {
		var owns bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM memberships WHERE user_id = $1 AND role = 'owner')`, u.ID).Scan(&owns); err != nil {
			return User{}, err
		}
		if !owns {
			err = s.createPersonalApp(ctx, tx, u)
		}
	}
	if err != nil {
		return User{}, err
	}
	return scanUser(tx.QueryRow(ctx, `UPDATE users u SET status = 'active', updated_at = $2 WHERE u.id = $1 RETURNING `+userCols, u.ID, s.now()))
}

// AcceptInvitation uses an invitation up for someone already signed in.
func (s *Service) AcceptInvitation(ctx context.Context, userID, token string) error {
	return pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		u, err := scanUser(tx.QueryRow(ctx, `SELECT `+userCols+` FROM users u WHERE u.id = $1 FOR UPDATE`, userID))
		if err != nil {
			return err
		}
		if u.Status != Active && u.Status != Pending {
			return ErrRefused
		}
		_, err = s.accept(ctx, tx, u, token)
		return err
	})
}

// Invite creates an invitation: to an application with a role, or, with an
// empty appID, to Clockwork itself. invitedBy is empty for the operator.
func (s *Service) Invite(ctx context.Context, appID string, role Role, invitedBy string) (NewInvitation, error) {
	inv := NewInvitation{Token: invitationPrefix + randomText()}
	inv.ID, inv.CreatedAt = ids.New("inv"), s.now()
	inv.ExpiresAt = inv.CreatedAt.Add(InvitationTTL)
	if appID != "" {
		if appID == defaultAppID {
			return NewInvitation{}, ErrNoMembers
		}
		if !ValidRole(role) {
			return NewInvitation{}, ErrRole
		}
		inv.ApplicationID, inv.Role = &appID, &role
	}
	if invitedBy != "" {
		inv.InvitedBy = &invitedBy
	}
	_, err := s.db.Exec(ctx, `INSERT INTO invitations (id, token_hash, application_id, role, invited_by, created_at, expires_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7)`, inv.ID, hash(inv.Token), inv.ApplicationID, inv.Role, inv.InvitedBy, inv.CreatedAt, inv.ExpiresAt)
	var pg *pgconn.PgError
	if errors.As(err, &pg) && pg.Code == "23503" { // foreign_key_violation
		return NewInvitation{}, ErrAppNotFound
	}
	if err != nil {
		return NewInvitation{}, err
	}
	return inv, nil
}

// Invitations lists the ones still waiting to be used, newest first: those to
// one application, or with an empty appID those to Clockwork itself.
func (s *Service) Invitations(ctx context.Context, appID string) ([]Invitation, error) {
	rows, err := s.db.Query(ctx, `SELECT id, application_id, role, invited_by, created_at, expires_at FROM invitations
		WHERE application_id IS NOT DISTINCT FROM nullif($1::text, '') AND used_at IS NULL AND expires_at > $2 ORDER BY id DESC`, appID, s.now())
	if err != nil {
		return nil, err
	}
	out, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (Invitation, error) {
		var i Invitation
		err := r.Scan(&i.ID, &i.ApplicationID, &i.Role, &i.InvitedBy, &i.CreatedAt, &i.ExpiresAt)
		i.CreatedAt, i.ExpiresAt = i.CreatedAt.UTC(), i.ExpiresAt.UTC()
		return i, err
	})
	if out == nil {
		out = []Invitation{}
	}
	return out, err
}

// RevokeInvitation deletes an unused invitation of appID (empty: to Clockwork).
func (s *Service) RevokeInvitation(ctx context.Context, appID, id string) error {
	tag, err := s.db.Exec(ctx, `DELETE FROM invitations WHERE id = $1 AND application_id IS NOT DISTINCT FROM nullif($2::text, '') AND used_at IS NULL`, id, appID)
	if err == nil && tag.RowsAffected() == 0 {
		return ErrInvitationNotFound
	}
	return err
}

// clean makes text from a provider safe to store and show: valid UTF-8, no
// control characters, at most 200 characters.
func clean(v string) string {
	v = strings.TrimSpace(strings.Map(func(r rune) rune {
		if r < ' ' || r == 0x7f {
			return -1
		}
		return r
	}, strings.ToValidUTF8(v, "")))
	if r := []rune(v); len(r) > 200 {
		v = string(r[:200])
	}
	return v
}
