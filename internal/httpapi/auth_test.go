package httpapi

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/farhan-hilmy/clockwork/internal/apps"
	"github.com/farhan-hilmy/clockwork/internal/users"
)

func member(role users.Role, appEnabled bool) Principal {
	return Principal{User: users.User{ID: "usr_1", Status: users.Active},
		Memberships: []users.Membership{{ApplicationID: "app_a", ApplicationEnabled: appEnabled, Role: role}}}
}

func TestPrincipalCan(t *testing.T) {
	admin := Principal{Admin: true}
	key := Principal{App: apps.Application{ID: "app_a"}}
	for _, tc := range []struct {
		name  string
		p     Principal
		a     Action
		appID string
		want  bool
	}{
		{"admin reads", admin, Read, "app_a", true},
		{"admin manages", admin, Manage, "app_a", true},
		{"key reads its own", key, Read, "app_a", true},
		{"key writes its own", key, Write, "app_a", true},
		{"key never manages", key, Manage, "app_a", false},
		{"key reads another", key, Read, "app_b", false},
		{"key writes another", key, Write, "app_b", false},
		{"key and an empty application", key, Read, "", false},
		{"key and an unset action", key, 0, "app_a", false},
		{"nobody reads", Principal{}, Read, "app_a", false},
		{"nobody and an empty application", Principal{}, Read, "", false},
		{"viewer reads", member(users.Viewer, true), Read, "app_a", true},
		{"viewer writes", member(users.Viewer, true), Write, "app_a", false},
		{"editor writes", member(users.Editor, true), Write, "app_a", true},
		{"editor manages", member(users.Editor, true), Manage, "app_a", false},
		{"owner manages", member(users.Owner, true), Manage, "app_a", true},
		{"owner of another", member(users.Owner, true), Read, "app_b", false},
		{"owner and an empty application", member(users.Owner, true), Read, "", false},
		{"owner reads a disabled application", member(users.Owner, false), Read, "app_a", true},
		{"owner writes a disabled application", member(users.Owner, false), Write, "app_a", false},
		{"unknown role reads", member("boss", true), Read, "app_a", false},
		{"a user who is not active", Principal{User: users.User{ID: "usr_1", Status: users.Pending},
			Memberships: member(users.Owner, true).Memberships}, Read, "app_a", false},
	} {
		if got := tc.p.can(tc.a, tc.appID); got != tc.want {
			t.Errorf("%s: can = %v, want %v", tc.name, got, tc.want)
		}
	}
}

func TestPrincipalScope(t *testing.T) {
	admin := Principal{Admin: true}
	key := Principal{App: apps.Application{ID: "app_a"}}
	for _, tc := range []struct {
		name      string
		p         Principal
		a         Action
		requested string
		want      Scope
		err       error
	}{
		{"admin lists everything", admin, Read, "", Scope{all: true}, nil},
		{"admin lists one", admin, Read, "app_b", Scope{appID: "app_b"}, nil},
		{"admin creates in the default", admin, Write, "", Scope{appID: apps.DefaultID}, nil},
		{"admin creates elsewhere", admin, Write, "app_b", Scope{appID: "app_b"}, nil},
		{"key lists its own", key, Read, "", Scope{appID: "app_a"}, nil},
		{"key asking for another still lists its own", key, Read, "app_b", Scope{appID: "app_a"}, nil},
		{"key creates in its own", key, Write, "", Scope{appID: "app_a"}, nil},
		{"key naming its own", key, Write, "app_a", Scope{appID: "app_a"}, nil},
		{"key creates elsewhere", key, Write, "app_b", Scope{}, errOtherApplication},
		{"key manages", key, Manage, "app_a", Scope{}, errNoScope},
		{"user must name an application", member(users.Owner, true), Read, "", Scope{}, errNameApplication},
		{"user creates without naming one", member(users.Owner, true), Write, "", Scope{}, errNameApplication},
		{"user lists theirs", member(users.Viewer, true), Read, "app_a", Scope{appID: "app_a"}, nil},
		{"user lists another", member(users.Owner, true), Read, "app_b", Scope{}, errHidden},
		{"viewer creates", member(users.Viewer, true), Write, "app_a", Scope{}, errRole},
		{"nobody lists", Principal{}, Read, "", Scope{}, errNoScope},
		{"nobody lists one", Principal{}, Read, "app_a", Scope{}, errNoScope},
		{"nobody creates", Principal{}, Write, "", Scope{}, errNoScope},
	} {
		got, err := tc.p.scope(tc.a, tc.requested)
		if got != tc.want || !errors.Is(err, tc.err) {
			t.Errorf("%s: scope = %+v, %v; want %+v, %v", tc.name, got, err, tc.want, tc.err)
		}
	}
}

// An empty domain filter lists every application, so only an explicit "all" may produce one.
func TestEmptyScopeIsNeverAFilter(t *testing.T) {
	if got := (Scope{all: true}).filter(); got != "" {
		t.Errorf("all: filter = %q, want empty", got)
	}
	if got := (Scope{appID: "app_a"}).filter(); got != "app_a" {
		t.Errorf("one: filter = %q, want app_a", got)
	}
	defer func() {
		if recover() == nil {
			t.Error("the zero Scope became a list filter")
		}
	}()
	_ = Scope{}.filter()
}

// A request that somehow reaches a handler without a principal gets nothing.
func TestNoPrincipalIsRefused(t *testing.T) {
	r := httptest.NewRequest(http.MethodGet, "/api/v1/tasks", nil)
	w := httptest.NewRecorder()
	if _, ok := listScope(w, r); ok || w.Code != http.StatusForbidden {
		t.Errorf("listScope: ok = %v, status = %d; want refused with 403", ok, w.Code)
	}
	w = httptest.NewRecorder()
	if _, ok := createScope(w, r, ""); ok || w.Code != http.StatusForbidden {
		t.Errorf("createScope: ok = %v, status = %d; want refused with 403", ok, w.Code)
	}
}
