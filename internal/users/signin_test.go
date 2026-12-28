package users

import (
	"errors"
	"strings"
	"testing"
)

func who(subject string) Identity {
	return Identity{Provider: "google", Subject: subject, Email: "sam@example.com", Name: "Sam"}
}

func (e *env) invite(t *testing.T, app string, role Role, by string) string {
	t.Helper()
	inv, err := e.Invite(t.Context(), app, role, by)
	if err != nil {
		t.Fatal(err)
	}
	return inv.Token
}

func (e *env) role(t *testing.T, app, user string) string {
	t.Helper()
	var r string
	_ = e.db.QueryRow(t.Context(), `SELECT role FROM memberships WHERE application_id = $1 AND user_id = $2`, app, user).Scan(&r)
	return r
}

func TestSignInModes(t *testing.T) {
	e := setup(t)
	for _, tc := range []struct {
		mode Signup
		want Status
		err  error
		apps int
	}{
		{SignupApproval, Pending, nil, 0},
		{SignupInvite, "", ErrInviteOnly, 0},
		{SignupOpen, Active, nil, 1},
		{"", "", ErrInviteOnly, 0}, // an unset mode lets no one in
	} {
		u, err := e.SignIn(t.Context(), who("mode-"+string(tc.mode)), tc.mode, "")
		if !errors.Is(err, tc.err) || u.Status != tc.want {
			t.Errorf("%q: %q, %v; want %q, %v", tc.mode, u.Status, err, tc.want, tc.err)
		}
		if n := e.count(t, `SELECT count(*) FROM memberships WHERE user_id = $1`, u.ID); n != tc.apps {
			t.Errorf("%q: %d applications, want %d", tc.mode, n, tc.apps)
		}
		if n := e.count(t, `SELECT count(*) FROM users WHERE subject = $1`, "mode-"+string(tc.mode)); tc.err != nil && n != 0 {
			t.Errorf("%q: a refused person left an account", tc.mode)
		}
	}
}

func TestSignInAgain(t *testing.T) {
	e := setup(t)
	first, err := e.SignIn(t.Context(), who("1"), SignupApproval, "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.Approve(t.Context(), first.ID); err != nil {
		t.Fatal(err)
	}
	// Known people get in whatever the mode, and their details are refreshed.
	id := who("1")
	id.Name, id.Email = "Sam\x00 \nNew"+strings.Repeat("x", 300), "new@example.com"
	again, err := e.SignIn(t.Context(), id, SignupInvite, "")
	if err != nil || again.ID != first.ID || again.Status != Active || again.Email != "new@example.com" || again.LastLoginAt == nil {
		t.Fatalf("again: %+v, %v", again, err)
	}
	if !strings.HasPrefix(again.Name, "Sam New") || len(again.Name) != 200 {
		t.Fatalf("name not cleaned: %q", again.Name)
	}
	// The same email from another provider is another person.
	other := Identity{Provider: "github", Subject: "1", Email: "new@example.com", Name: "Sam"}
	if u, err := e.SignIn(t.Context(), other, SignupApproval, ""); err != nil || u.ID == first.ID || u.Status != Pending {
		t.Fatalf("matching email: %+v, %v", u, err)
	}
	// The same new person twice at once is one account.
	in := func() error { _, err := e.SignIn(t.Context(), who("twice"), SignupOpen, ""); return err }
	if a, b := both(in, in); a != nil || b != nil {
		t.Fatalf("twice at once: %v, %v", a, b)
	}
	if n := e.count(t, `SELECT count(*) FROM users u JOIN memberships m ON m.user_id = u.id WHERE u.subject = 'twice'`); n != 1 {
		t.Fatalf("%d accounts and applications, want 1", n)
	}
}

func TestRefusedUsersStayOut(t *testing.T) {
	e := setup(t)
	owner := e.user(t, "Owner", Active)
	app := e.app(t, "shared", map[string]Role{owner: Owner})
	for _, st := range []Status{Rejected, Disabled} {
		id := e.user(t, "x", st) // its subject is its id
		for _, token := range []string{"", e.invite(t, app, Editor, owner), e.invite(t, "", "", "")} {
			if _, err := e.SignIn(t.Context(), who(id), SignupOpen, token); !errors.Is(err, ErrRefused) {
				t.Errorf("%s user, invitation %v: %v, want ErrRefused", st, token != "", err)
			}
		}
		if err := e.AcceptInvitation(t.Context(), id, e.invite(t, app, Editor, owner)); !errors.Is(err, ErrRefused) {
			t.Errorf("%s user accepts: %v", st, err)
		}
	}
	if n := e.count(t, `SELECT count(*) FROM invitations WHERE used_at IS NOT NULL`); n != 0 {
		t.Errorf("%d invitations used up by people who stayed out", n)
	}
}

func TestPendingCap(t *testing.T) {
	e := setup(t)
	e.exec(t, `INSERT INTO users (id, provider, subject, status, created_at) SELECT 'usr_' || i, 'google', 'p' || i, 'pending', $1 FROM generate_series(1, $2::int) i`,
		e.now, MaxPending-1)
	a, b := both(
		func() error { _, err := e.SignIn(t.Context(), who("a"), SignupApproval, ""); return err },
		func() error { _, err := e.SignIn(t.Context(), who("b"), SignupApproval, ""); return err })
	if (a == nil) == (b == nil) || !errors.Is(errors.Join(a, b), ErrTooManyPending) {
		t.Fatalf("two people for the last place: %v, %v; want one ErrTooManyPending", a, b)
	}
	// Someone already waiting, or invited, is not affected.
	if _, err := e.SignIn(t.Context(), who("p1"), SignupApproval, ""); err != nil {
		t.Fatalf("a waiting person signs in again: %v", err)
	}
	if u, err := e.SignIn(t.Context(), who("invited"), SignupApproval, e.invite(t, "", "", "")); err != nil || u.Status != Active {
		t.Fatalf("invited: %+v, %v", u, err)
	}
}

func TestInvitations(t *testing.T) {
	e := setup(t)
	ctx := t.Context()
	owner := e.user(t, "Owner", Active)
	app := e.app(t, "shared", map[string]Role{owner: Owner})

	// To Clockwork: in, with a personal application, whatever the mode.
	u, err := e.SignIn(ctx, who("1"), SignupInvite, e.invite(t, "", "", ""))
	if err != nil || u.Status != Active || e.count(t, `SELECT count(*) FROM memberships WHERE user_id = $1 AND role = 'owner'`, u.ID) != 1 {
		t.Fatalf("invited to Clockwork: %+v, %v", u, err)
	}
	// To an application: that role there, and nothing else.
	v, err := e.SignIn(ctx, who("2"), SignupInvite, e.invite(t, app, Viewer, owner))
	if err != nil || v.Status != Active || e.role(t, app, v.ID) != "viewer" || e.count(t, `SELECT count(*) FROM memberships WHERE user_id = $1`, v.ID) != 1 {
		t.Fatalf("invited to an application: %+v, %v", v, err)
	}
	// Someone waiting for approval gets in through an invitation.
	p, err := e.SignIn(ctx, who("3"), SignupApproval, "")
	if err != nil || p.Status != Pending {
		t.Fatal(p, err)
	}
	if err := e.AcceptInvitation(ctx, p.ID, e.invite(t, app, Editor, owner)); err != nil || e.role(t, app, p.ID) != "editor" {
		t.Fatalf("pending user accepts: %v", err)
	}
	if n := e.count(t, `SELECT count(*) FROM users WHERE id = $1 AND status = 'active'`, p.ID); n != 1 {
		t.Fatal("accepting did not make the user active")
	}
	// A role can go up, never down.
	for _, step := range []struct{ invite, want Role }{{Viewer, Editor}, {Owner, Owner}, {Editor, Owner}} {
		if err := e.AcceptInvitation(ctx, p.ID, e.invite(t, app, step.invite, owner)); err != nil || e.role(t, app, p.ID) != string(step.want) {
			t.Errorf("invited as %s: role %s, %v; want %s", step.invite, e.role(t, app, p.ID), err, step.want)
		}
	}

	// One link, two people at once: one gets in.
	link := e.invite(t, app, Viewer, owner)
	a, b := both(
		func() error { _, err := e.SignIn(ctx, who("race-a"), SignupInvite, link); return err },
		func() error { _, err := e.SignIn(ctx, who("race-b"), SignupInvite, link); return err })
	if (a == nil) == (b == nil) || !errors.Is(errors.Join(a, b), ErrInvitation) {
		t.Fatalf("one link, two people: %v, %v; want one ErrInvitation", a, b)
	}
	if n := e.count(t, `SELECT count(*) FROM users WHERE subject LIKE 'race-%'`); n != 1 {
		t.Fatalf("%d accounts from one link, want 1", n)
	}

	// Links that no longer work.
	expired := e.invite(t, app, Viewer, owner)
	e.now = e.now.Add(InvitationTTL)
	revoked, err := e.Invite(ctx, app, Viewer, owner)
	if err != nil {
		t.Fatal(err)
	}
	if err := e.RevokeInvitation(ctx, "", revoked.ID); !errors.Is(err, ErrInvitationNotFound) {
		t.Errorf("revoked through the wrong application: %v", err)
	}
	if err := e.RevokeInvitation(ctx, app, revoked.ID); err != nil {
		t.Fatal(err)
	}
	for name, token := range map[string]string{"expired": expired, "revoked": revoked.Token, "used": link, "unknown": "cwi_nope", "not a token": "x"} {
		if _, err := e.SignIn(ctx, who("late"), SignupOpen, token); !errors.Is(err, ErrInvitation) {
			t.Errorf("%s link: %v, want ErrInvitation", name, err)
		}
	}

	list, err := e.Invitations(ctx, app)
	if err != nil || len(list) != 0 {
		t.Errorf("used, expired and revoked invitations are listed: %+v, %v", list, err)
	}
	e.invite(t, app, Viewer, "")
	if list, _ := e.Invitations(ctx, app); len(list) != 1 || *list[0].Role != Viewer || list[0].InvitedBy != nil {
		t.Errorf("list: %+v", list)
	}
	if list, _ := e.Invitations(ctx, ""); len(list) != 0 {
		t.Errorf("an application's invitation is listed as one to Clockwork: %+v", list)
	}

	if _, err := e.Invite(ctx, "app_clockwork", Viewer, ""); !errors.Is(err, ErrNoMembers) {
		t.Errorf("invite to the default application: %v", err)
	}
	if _, err := e.Invite(ctx, app, "boss", ""); !errors.Is(err, ErrRole) {
		t.Errorf("unknown role: %v", err)
	}
	if _, err := e.Invite(ctx, "app_nope", Viewer, ""); !errors.Is(err, ErrAppNotFound) {
		t.Errorf("unknown application: %v", err)
	}
}

// A link an owner kept must not let them, or a friend, back in.
func TestInvitationsOfFormerOwners(t *testing.T) {
	e := setup(t)
	ctx := t.Context()
	for _, tc := range []struct {
		name string
		do   func(app, owner string) error
	}{
		{"removed", func(app, o string) error { return e.RemoveMember(ctx, app, o) }},
		{"demoted", func(app, o string) error { return e.SetRole(ctx, app, o, Viewer) }},
		{"disabled", func(_, o string) error { _, err := e.SetEnabled(ctx, o, false); return err }},
		{"deleted", func(_, o string) error { return e.Delete(ctx, o) }},
	} {
		stays, leaves := e.user(t, "Stays", Active), e.user(t, "Leaves", Active)
		app := e.app(t, "shared-"+tc.name, map[string]Role{stays: Owner, leaves: Owner})
		link := e.invite(t, app, Owner, leaves)
		if err := tc.do(app, leaves); err != nil {
			t.Fatal(err)
		}
		if _, err := e.SignIn(ctx, who("friend"), SignupOpen, link); !errors.Is(err, ErrInvitation) {
			t.Errorf("a %s owner's link still works: %v", tc.name, err)
		}
	}
}
