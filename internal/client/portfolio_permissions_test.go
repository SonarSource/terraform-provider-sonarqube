package client

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
)

// The list of a group can have other groups, and the list of a user can have
// other users: only the roles of the principal count.
func TestGetPortfolioRoles(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		switch {
		case q.Get("portfolioId") != "p":
			w.WriteHeader(http.StatusNotFound)
			fmt.Fprint(w, `{"message":"portfolio not found"}`)
		case r.URL.Path == portfolioGroupRolesPath && q.Get("groupIds") == "g":
			fmt.Fprint(w, `{"portfolioGroupRoles":[{"id":"r1","groupId":"g","role":"view"},{"id":"r2","groupId":"other","role":"admin"}]}`)
		case r.URL.Path == portfolioUsersPath && q.Get("userIds") == "u":
			fmt.Fprint(w, `{"users":[{"userId":"u","roles":[{"id":"r3","name":"admin"},{"id":"r4","name":"edit"}]},{"userId":"other","roles":[{"id":"r5","name":"view"}]}]}`)
		default:
			t.Errorf("unexpected request: %s", r.URL)
		}
	}))
	defer srv.Close()
	c := newTestClient(srv)

	group, err := c.GetPortfolioRoles(t.Context(), "p", PortfolioPrincipal{Group: true, ID: "g"})
	if err != nil || fmt.Sprint(group) != "[{r1 view}]" {
		t.Errorf("group roles = %v, %v", group, err)
	}
	user, err := c.GetPortfolioRoles(t.Context(), "p", PortfolioPrincipal{ID: "u"})
	if err != nil || fmt.Sprint(user) != "[{r3 admin} {r4 edit}]" {
		t.Errorf("user roles = %v, %v", user, err)
	}
	if _, err := c.GetPortfolioRoles(t.Context(), "gone", PortfolioPrincipal{ID: "u"}); !errors.Is(err, ErrNotFound) {
		t.Errorf("missing portfolio: err = %v", err)
	}
}

// A group role goes to the group endpoint with groupId, and a user role to
// the user endpoint with userId. A remove of a missing grant is success.
func TestAddAndRemovePortfolioRole(t *testing.T) {
	requests := map[string]map[string]string{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]string
		json.NewDecoder(r.Body).Decode(&body)
		requests[r.Method+" "+r.URL.Path] = body
		switch r.Method {
		case http.MethodPost:
			w.WriteHeader(http.StatusCreated)
			fmt.Fprint(w, `{"id":"r"}`)
		case http.MethodDelete:
			w.WriteHeader(http.StatusNotFound)
			fmt.Fprint(w, `{"message":"Role not found"}`)
		}
	}))
	defer srv.Close()
	c := newTestClient(srv)

	if err := c.AddPortfolioRole(t.Context(), "p", PortfolioPrincipal{Group: true, ID: "g"}, PortfolioRoleView); err != nil {
		t.Fatal(err)
	}
	if err := c.AddPortfolioRole(t.Context(), "p", PortfolioPrincipal{ID: "u"}, PortfolioRoleEdit); err != nil {
		t.Fatal(err)
	}
	if err := c.RemovePortfolioRole(t.Context(), PortfolioPrincipal{Group: true, ID: "g"}, "r9"); err != nil {
		t.Errorf("remove of a missing grant: %v", err)
	}
	if got := fmt.Sprint(requests["POST "+portfolioGroupRolesPath]); got != "map[groupId:g portfolioId:p role:view]" {
		t.Errorf("group body = %s", got)
	}
	if got := fmt.Sprint(requests["POST "+portfolioUsersPath]); got != "map[portfolioId:p role:edit userId:u]" {
		t.Errorf("user body = %s", got)
	}
	if _, ok := requests["DELETE "+portfolioGroupRolesPath+"/r9"]; !ok {
		t.Errorf("requests = %v", requests)
	}
}

func TestIsLastPortfolioAdmin(t *testing.T) {
	last := &APIError{StatusCode: http.StatusForbidden, Messages: []string{"Cannot remove the last user with role 'admin' on portfolio."}}
	other := &APIError{StatusCode: http.StatusForbidden, Messages: []string{"Role 'edit' required"}}
	if !IsLastPortfolioAdmin(fmt.Errorf("remove: %w", last)) || IsLastPortfolioAdmin(other) {
		t.Error("IsLastPortfolioAdmin does not tell the last-admin refusal")
	}
}

// The search matches part of the login, so only the exact login counts.
func TestFindPortfolioUserID(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		if q.Get("resourceType") != "portfolio" || q.Get("resourceId") != "p" {
			t.Errorf("unexpected request: %s", r.URL)
		}
		fmt.Fprint(w, `{"users":[{"id":"u2","login":"alice-2"},{"id":"u1","login":"alice"}],"page":{"total":2}}`)
	}))
	defer srv.Close()
	c := newTestClient(srv)

	if id, err := c.FindPortfolioUserID(t.Context(), "p", "alice"); err != nil || id != "u1" {
		t.Errorf("alice = %s, %v", id, err)
	}
	if _, err := c.FindPortfolioUserID(t.Context(), "p", "ali"); !errors.Is(err, ErrNotFound) {
		t.Errorf("ali: err = %v", err)
	}
}

// The list pages, and only the users with admin count.
func TestPortfolioUserAdmins(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		if r.URL.Path != portfolioUsersPath || q.Get("portfolioId") != "p" || q.Has("userIds") {
			t.Errorf("unexpected request: %s", r.URL)
		}
		if q.Get("pageIndex") == "1" {
			fmt.Fprint(w, `{"users":[{"userId":"a","roles":[{"id":"r1","name":"admin"}]},{"userId":"e","roles":[{"id":"r2","name":"edit"}]}],"page":{"total":3}}`)
			return
		}
		fmt.Fprint(w, `{"users":[{"userId":"b","roles":[{"id":"r3","name":"view"},{"id":"r4","name":"admin"}]}],"page":{"total":3}}`)
	}))
	defer srv.Close()
	admins, err := newTestClient(srv).PortfolioUserAdmins(t.Context(), "p")
	if err != nil || fmt.Sprint(admins) != "[a b]" {
		t.Errorf("admins = %v, err = %v", admins, err)
	}
}

func TestTokenUserLogin(t *testing.T) {
	for _, tc := range []struct{ body, want string }{
		{`{"login":"alice","userTokens":[{"name":"t"}]}`, "alice"},
		{`{"userTokens":[]}`, ""},
	} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path != "/api/user_tokens/search" || r.URL.RawQuery != "" {
				t.Errorf("unexpected request: %s", r.URL)
			}
			fmt.Fprint(w, tc.body)
		}))
		login, err := newTestClient(srv).TokenUserLogin(t.Context())
		srv.Close()
		if login != tc.want || (err != nil) != (tc.want == "") {
			t.Errorf("body %s: login = %q, err = %v", tc.body, login, err)
		}
	}
}
