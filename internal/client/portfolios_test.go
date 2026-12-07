package client

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
)

// A create of an automatic mode sends the branch only when it has one. An
// update sends an empty branch to clear it. Other modes never send it.
func TestPortfolioBodyBranch(t *testing.T) {
	for _, tc := range []struct {
		selection, branch string
		update            bool
		want              string
	}{
		{PortfolioSelectionRegex, "", false, "<nil>"},
		{PortfolioSelectionRegex, "dev", false, "dev"},
		{PortfolioSelectionRegex, "", true, ""},
		{PortfolioSelectionNone, "", true, "<nil>"},
	} {
		got := "<nil>"
		if branch := (PortfolioDefinition{Selection: tc.selection, Branch: tc.branch}).body("", tc.update).BranchKey; branch != nil {
			got = *branch
		}
		if got != tc.want {
			t.Errorf("%+v: branchKey = %q", tc, got)
		}
	}
}

// The server ignores the fields of a mode without selection, so the body
// always has it. A create without a branch leaves branchKey out.
func TestCreatePortfolioSendsSelectionAndDraft(t *testing.T) {
	var body map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != portfoliosPath {
			t.Errorf("unexpected request: %s %s", r.Method, r.URL.Path)
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Error(err)
		}
		w.WriteHeader(http.StatusCreated)
		fmt.Fprint(w, `{"id":"portfolio-id","enterpriseId":"enterprise-id","rootPortfolioId":"portfolio-id","parentPortfolioId":null}`)
	}))
	defer srv.Close()

	portfolio, err := newTestClient(srv).CreatePortfolio(t.Context(), "enterprise-id", PortfolioDefinition{
		Name: "n", Selection: PortfolioSelectionProjects, BranchIDs: []string{"branch-id"}, Branch: "ignored", Tags: []string{"ignored"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if portfolio.ID != "portfolio-id" || portfolio.ParentPortfolioID != nil {
		t.Errorf("portfolio = %+v", portfolio)
	}
	for field, want := range map[string]any{"selection": "projects", "isDraft": false, "description": "", "enterpriseId": "enterprise-id"} {
		if body[field] != want {
			t.Errorf("%s = %v, want %v", field, body[field], want)
		}
	}
	for _, field := range []string{"branchKey", "tags"} {
		if _, ok := body[field]; ok {
			t.Errorf("the body has %s, which is not a field of the mode: %v", field, body)
		}
	}
	if fmt.Sprint(body["projects"]) != "[map[branchId:branch-id]]" {
		t.Errorf("projects = %v", body["projects"])
	}
}

// An update sends an empty branchKey to clear it, no enterpriseId, and no
// isDraft, so that a draft stays a draft.
func TestUpdatePortfolio(t *testing.T) {
	var body map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPatch || r.URL.Path != portfoliosPath+"/portfolio-id" {
			t.Errorf("unexpected request: %s %s", r.Method, r.URL.Path)
		}
		json.NewDecoder(r.Body).Decode(&body)
		fmt.Fprint(w, `{"id":"portfolio-id"}`)
	}))
	defer srv.Close()

	_, err := newTestClient(srv).UpdatePortfolio(t.Context(), "portfolio-id", PortfolioDefinition{
		Name: "n", Selection: PortfolioSelectionTags, Tags: []string{"a"},
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, field := range []string{"enterpriseId", "isDraft"} {
		if _, ok := body[field]; ok {
			t.Errorf("the body has %s: %v", field, body)
		}
	}
	if body["branchKey"] != "" || body["selection"] != "tags" {
		t.Errorf("body = %v", body)
	}
}

func TestDeletePortfolioAcceptsNotFound(t *testing.T) {
	for _, tc := range []struct {
		status  int
		wantErr bool
	}{{http.StatusNoContent, false}, {http.StatusNotFound, false}, {http.StatusForbidden, true}} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method != http.MethodDelete {
				t.Errorf("method = %s", r.Method)
			}
			w.WriteHeader(tc.status)
		}))
		err := newTestClient(srv).DeletePortfolio(t.Context(), "portfolio-id")
		srv.Close()
		if (err != nil) != tc.wantErr {
			t.Errorf("status %d: err = %v", tc.status, err)
		}
	}
}

func TestGetPortfolioNotFound(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNotFound)
		fmt.Fprint(w, `{"message":"portfolio not found: 'portfolio-id'"}`)
	}))
	defer srv.Close()
	if _, err := newTestClient(srv).GetPortfolio(t.Context(), "portfolio-id"); !errors.Is(err, ErrNotFound) {
		t.Errorf("err = %v, want ErrNotFound", err)
	}
}

func TestListPortfoliosReadsEachPage(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("enterpriseId") != "enterprise-id" {
			t.Errorf("query = %s", r.URL.RawQuery)
		}
		if r.URL.Query().Get("pageIndex") == "1" {
			fmt.Fprint(w, `{"portfolios":[{"id":"p1"}],"page":{"total":2}}`)
			return
		}
		fmt.Fprint(w, `{"portfolios":[{"id":"p2"}],"page":{"total":2}}`)
	}))
	defer srv.Close()
	portfolios, err := newTestClient(srv).ListPortfolios(t.Context(), "enterprise-id")
	if err != nil || len(portfolios) != 2 || portfolios[1].ID != "p2" {
		t.Errorf("ListPortfolios() = %v, %v", portfolios, err)
	}
}

func TestListProjectBranches(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/project_branches/list" || r.URL.Query().Get("project") != "my-project" {
			t.Errorf("unexpected request: %s", r.URL)
		}
		fmt.Fprint(w, `{"branches":[{"branchId":"b1","name":"main","isMain":true,"type":"LONG"},{"branchId":"b2","name":"feature","type":"SHORT"}]}`)
	}))
	defer srv.Close()
	branches, err := newTestClient(srv).ListProjectBranches(t.Context(), "my-project")
	if err != nil || len(branches) != 2 || branches[1] != (ProjectBranch{ID: "b2", Name: "feature", Type: "SHORT"}) {
		t.Errorf("ListProjectBranches() = %+v, %v", branches, err)
	}
}

func TestFindOrganizationsByUUID(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("ids") != "u1,u2" || r.URL.Query().Has("organizationKey") {
			t.Errorf("query = %s", r.URL.RawQuery)
		}
		fmt.Fprint(w, `[{"uuidV4":"u1","key":"my-org"}]`)
	}))
	defer srv.Close()
	organizations, err := newTestClient(srv).FindOrganizationsByUUID(t.Context(), []string{"u1", "u2"})
	if err != nil || len(organizations) != 1 || organizations[0].Key != "my-org" {
		t.Errorf("FindOrganizationsByUUID() = %v, %v", organizations, err)
	}
}

// Without an organization, the project list has no organization filter and
// accepts projects of each organization.
func TestFindProjectsByKeyInAllOrganizations(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Has("organizationIds") {
			t.Errorf("query = %s", r.URL.RawQuery)
		}
		fmt.Fprint(w, `{"projects":[{"id":"p1","key":"a","organizationId":"o1"},{"id":"p2","key":"b","organizationId":"o2"}],"page":{"total":2}}`)
	}))
	defer srv.Close()
	projects, err := newTestClient(srv).FindProjectsByKey(t.Context(), "", []string{"a", "b"})
	if err != nil || len(projects) != 2 {
		t.Errorf("FindProjectsByKey() = %v, %v", projects, err)
	}
}

func TestPortfolioCallsReturnTheAPIError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusBadRequest)
		fmt.Fprint(w, `{"message":"refused"}`)
	}))
	defer srv.Close()
	c := newTestClient(srv)
	definition := PortfolioDefinition{Selection: PortfolioSelectionOrganizations, OrganizationIDs: []string{"u1"}}
	_, createErr := c.CreatePortfolio(t.Context(), "e", definition)
	_, getErr := c.GetPortfolio(t.Context(), "p")
	_, listErr := c.ListPortfolios(t.Context(), "e")
	_, updateErr := c.UpdatePortfolio(t.Context(), "p", definition)
	_, branchErr := c.ListProjectBranches(t.Context(), "k")
	_, orgErr := c.FindOrganizationsByUUID(t.Context(), []string{"u1"})
	for i, err := range []error{createErr, getErr, listErr, updateErr, branchErr, orgErr} {
		if !IsStatus(err, http.StatusBadRequest) {
			t.Errorf("call %d: err = %v, want the 400", i, err)
		}
	}
}
