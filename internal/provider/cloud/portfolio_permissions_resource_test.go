package cloud

import (
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/SonarSource/terraform-provider-sonarqube/internal/provider/providertest"
)

const (
	theGroupID = "00000000-0000-4000-8000-0000000000a1"
	theUserID  = "00000000-0000-4000-8000-0000000000b1"
	// tokenUserID is the ID of the user token-user.
	tokenUserID = "00000000-0000-4000-8000-0000000000b2"
)

// fakePortfolioRoles holds the roles of each principal on the portfolio
// thePortfolioID, by role name and grant ID. The user alice has theUserID,
// and the search for her also finds alice-2. A sub-portfolio has the ID "child".
// self is the login of the token user. lastAdmin makes the server refuse to
// remove an admin grant.
type fakePortfolioRoles struct {
	roles     map[string]map[string]string
	self      string
	lastAdmin bool
	deletes   []string
}

func newFakePortfolioRoles(t *testing.T, roles map[string][]string) (*fakePortfolioRoles, *portfolioPermissionsResource) {
	t.Helper()
	f := &fakePortfolioRoles{roles: map[string]map[string]string{}, self: "token-user"}
	for principal, names := range roles {
		for _, name := range names {
			f.grant(principal, name)
		}
	}
	srv := httptest.NewServer(http.HandlerFunc(f.serve))
	t.Cleanup(srv.Close)
	return f, &portfolioPermissionsResource{portfolioMapper: portfolioMapper{client: providertest.NewCloudClient(srv)}}
}

func (f *fakePortfolioRoles) grant(principal, name string) string {
	if f.roles[principal] == nil {
		f.roles[principal] = map[string]string{}
	}
	if f.roles[principal][name] == "" {
		f.roles[principal][name] = principal + "-" + name
	}
	return f.roles[principal][name]
}

func (f *fakePortfolioRoles) serve(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	switch {
	case r.URL.Path == portfoliosPath+"/"+thePortfolioID:
		fmt.Fprintf(w, `{"id":%q,"rootPortfolioId":%q}`, thePortfolioID, thePortfolioID)
	case r.URL.Path == portfoliosPath+"/child":
		fmt.Fprintf(w, `{"id":"child","rootPortfolioId":%q,"parentPortfolioId":%q}`, thePortfolioID, thePortfolioID)
	case r.URL.Path == "/api/user_tokens/search":
		fmt.Fprintf(w, `{"login":%q}`, f.self)
	case r.URL.Path == "/organizations/users" && q.Get("q") == "token-user":
		fmt.Fprintf(w, `{"users":[{"id":%q,"login":"token-user"}],"page":{"total":1}}`, tokenUserID)
	case r.URL.Path == "/organizations/users":
		fmt.Fprintf(w, `{"users":[{"id":"other","login":"alice-2"},{"id":%q,"login":"alice"}],"page":{"total":2}}`, theUserID)
	case r.Method == http.MethodGet && q.Get("portfolioId") != thePortfolioID:
		w.WriteHeader(http.StatusNotFound)
		fmt.Fprint(w, `{"message":"portfolio not found"}`)
	case r.Method == http.MethodGet:
		f.list(w, r.URL.Path, q)
	case r.Method == http.MethodPost:
		var body map[string]string
		json.NewDecoder(r.Body).Decode(&body)
		w.WriteHeader(http.StatusCreated)
		fmt.Fprintf(w, `{"id":%q}`, f.grant(body["groupId"]+body["userId"], body["role"]))
	case r.Method == http.MethodDelete:
		f.remove(w, r.URL.Path[strings.LastIndex(r.URL.Path, "/")+1:])
	default:
		w.WriteHeader(http.StatusNotFound)
	}
}

// list answers the role list of a group or of a user.
func (f *fakePortfolioRoles) list(w http.ResponseWriter, path string, q url.Values) {
	if path == "/enterprises/portfolio-group-roles" {
		var roles []map[string]string
		grants := f.roles[q.Get("groupIds")]
		for _, name := range slices.Sorted(maps.Keys(grants)) {
			roles = append(roles, map[string]string{"id": grants[name], "groupId": q.Get("groupIds"), "role": name})
		}
		json.NewEncoder(w).Encode(map[string]any{"portfolioGroupRoles": roles})
		return
	}
	// Without userIds, the list has all the users. The group has theGroupID.
	userIDs := []string{q.Get("userIds")}
	if userIDs[0] == "" {
		userIDs = slices.DeleteFunc(slices.Sorted(maps.Keys(f.roles)), func(id string) bool { return id == theGroupID })
	}
	var users []any
	for _, userID := range userIDs {
		var roles []map[string]string
		grants := f.roles[userID]
		for _, name := range slices.Sorted(maps.Keys(grants)) {
			roles = append(roles, map[string]string{"id": grants[name], "name": name})
		}
		users = append(users, map[string]any{"userId": userID, "roles": roles})
	}
	json.NewEncoder(w).Encode(map[string]any{"users": users, "page": map[string]int{"total": len(users)}})
}

// remove deletes a grant, and refuses the admin grant when lastAdmin is set.
func (f *fakePortfolioRoles) remove(w http.ResponseWriter, id string) {
	if f.lastAdmin && strings.HasSuffix(id, "-admin") {
		w.WriteHeader(http.StatusForbidden)
		fmt.Fprint(w, `{"message":"Cannot remove the last user with role 'admin' on portfolio."}`)
		return
	}
	f.deletes = append(f.deletes, id)
	for _, roles := range f.roles {
		for name, roleID := range roles {
			if roleID == id {
				delete(roles, name)
			}
		}
	}
	w.WriteHeader(http.StatusNoContent)
}

func portfolioPermissionsSchema(t *testing.T) schema.Schema {
	t.Helper()
	var resp resource.SchemaResponse
	NewPortfolioPermissionsResource().Schema(t.Context(), resource.SchemaRequest{}, &resp)
	return resp.Schema
}

func portfolioPermissions(portfolioID, groupID, login string, permissions ...string) portfolioPermissionsModel {
	values := make([]attr.Value, len(permissions))
	for i, p := range permissions {
		values[i] = types.StringValue(p)
	}
	model := portfolioPermissionsModel{ID: types.StringUnknown(), PortfolioID: types.StringValue(portfolioID),
		GroupID: types.StringNull(), Login: types.StringNull(), Permissions: types.SetValueMust(types.StringType, values)}
	if groupID != "" {
		model.GroupID = types.StringValue(groupID)
	} else {
		model.Login = types.StringValue(login)
	}
	return model
}

func createPortfolioPermissions(t *testing.T, r *portfolioPermissionsResource, model portfolioPermissionsModel) resource.CreateResponse {
	t.Helper()
	s := portfolioPermissionsSchema(t)
	plan := tfsdk.Plan{Schema: s, Raw: providertest.EmptyState(t, s).Raw}
	if d := plan.Set(t.Context(), &model); d.HasError() {
		t.Fatal(d)
	}
	resp := resource.CreateResponse{State: providertest.EmptyState(t, s)}
	r.Create(t.Context(), resource.CreateRequest{Plan: plan}, &resp)
	return resp
}

func portfolioPermissionsState(t *testing.T, model portfolioPermissionsModel) tfsdk.State {
	t.Helper()
	state := providertest.EmptyState(t, portfolioPermissionsSchema(t))
	model.ID = types.StringValue(model.importID())
	if d := state.Set(t.Context(), &model); d.HasError() {
		t.Fatal(d)
	}
	return state
}

func roleSet(f *fakePortfolioRoles, principal string) []string {
	var names []string
	for name := range f.roles[principal] {
		names = append(names, name)
	}
	slices.Sort(names)
	return names
}

// Create takes control of the roles that the principal has, and keeps the
// roles of other principals.
func TestPortfolioPermissionsCreate(t *testing.T) {
	for _, tc := range []struct {
		name      string
		model     portfolioPermissionsModel
		principal string
		want      string
	}{
		{"group", portfolioPermissions(thePortfolioID, theGroupID, "", "edit"), theGroupID, "[edit]"},
		{"user by exact login", portfolioPermissions(thePortfolioID, "", "alice", "admin", "view"), theUserID, "[admin view]"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f, r := newFakePortfolioRoles(t, map[string][]string{theGroupID: {"view"}, theUserID: {"admin", "edit", "view"}, "other": {"view"}})
			resp := createPortfolioPermissions(t, r, tc.model)
			if resp.Diagnostics.HasError() {
				t.Fatal(resp.Diagnostics)
			}
			if got := fmt.Sprint(roleSet(f, tc.principal)); got != tc.want {
				t.Errorf("roles = %s, want %s", got, tc.want)
			}
			if got := fmt.Sprint(roleSet(f, "other")); got != "[view]" {
				t.Errorf("roles of another principal = %s", got)
			}
			if got := providertest.ReadModel[portfolioPermissionsModel](t, resp.State); got.ID.ValueString() != tc.model.importID() {
				t.Errorf("id = %s", got.ID)
			}
		})
	}
}

func TestPortfolioPermissionsCreateFailures(t *testing.T) {
	for _, tc := range []struct {
		name  string
		model portfolioPermissionsModel
		want  string
	}{
		{"sub-portfolio", portfolioPermissions("child", theGroupID, "", "view"),
			"A sub-portfolio gets its roles from its root portfolio. Use the root portfolio " + thePortfolioID + " instead."},
		{"missing portfolio", portfolioPermissions("gone", theGroupID, "", "view"), "Portfolio gone not found"},
		{"unknown login", portfolioPermissions(thePortfolioID, "", "ali", "view"), "User ali not found"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, r := newFakePortfolioRoles(t, nil)
			providertest.AssertDiagnosticsContain(t, createPortfolioPermissions(t, r, tc.model).Diagnostics, tc.want)
		})
	}
}

// A destroy removes admin last. When the server refuses it, admin stays.
func TestPortfolioPermissionsDelete(t *testing.T) {
	model := portfolioPermissions(thePortfolioID, "", "alice", "admin", "edit", "view")
	f, r := newFakePortfolioRoles(t, map[string][]string{theUserID: {"admin", "edit", "view"}})
	f.lastAdmin = true
	var resp resource.DeleteResponse
	r.Delete(t.Context(), resource.DeleteRequest{State: portfolioPermissionsState(t, model)}, &resp)
	providertest.AssertDiagnosticsContain(t, resp.Diagnostics, "Give admin to another user first.")
	if got := fmt.Sprint(roleSet(f, theUserID)); got != "[admin]" {
		t.Errorf("roles = %s, want admin", got)
	}

	// The token user cannot remove its own admin role.
	f.lastAdmin = false
	f.self = "alice"
	resp = resource.DeleteResponse{}
	r.Delete(t.Context(), resource.DeleteRequest{State: portfolioPermissionsState(t, model)}, &resp)
	providertest.AssertDiagnosticsContain(t, resp.Diagnostics, "The token user cannot remove its own admin role")
	if got := fmt.Sprint(roleSet(f, theUserID)); got != "[admin]" {
		t.Errorf("roles = %s, want admin", got)
	}

	// When the server permits it, admin goes too.
	f.self = "token-user"
	resp = resource.DeleteResponse{}
	r.Delete(t.Context(), resource.DeleteRequest{State: portfolioPermissionsState(t, model)}, &resp)
	if resp.Diagnostics.HasError() || fmt.Sprint(f.deletes) != "["+theUserID+"-edit "+theUserID+"-view "+theUserID+"-admin]" {
		t.Errorf("deletes = %v, diagnostics = %v", f.deletes, resp.Diagnostics)
	}
}

func TestPortfolioPermissionsRead(t *testing.T) {
	for _, tc := range []struct {
		name        string
		model       portfolioPermissionsModel
		want        string
		wantWarning bool
	}{
		{"roles", portfolioPermissions(thePortfolioID, theGroupID, "", "view"), `["edit","view"]`, false},
		{"no roles", portfolioPermissions(thePortfolioID, "", "alice", "view"), "", false},
		{"missing portfolio", portfolioPermissions("gone", theGroupID, "", "view"), "", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, r := newFakePortfolioRoles(t, map[string][]string{theGroupID: {"edit", "view"}})
			state := portfolioPermissionsState(t, tc.model)
			resp := resource.ReadResponse{State: state}
			r.Read(t.Context(), resource.ReadRequest{State: state}, &resp)
			if resp.Diagnostics.HasError() || (resp.Diagnostics.WarningsCount() > 0) != tc.wantWarning {
				t.Fatal(resp.Diagnostics)
			}
			if tc.want == "" {
				if !resp.State.Raw.IsNull() {
					t.Error("the resource stays in the state")
				}
				return
			}
			if got := providertest.ReadModel[portfolioPermissionsModel](t, resp.State).Permissions.String(); got != tc.want {
				t.Errorf("permissions = %s, want %s", got, tc.want)
			}
		})
	}
}

func TestPortfolioPermissionsImport(t *testing.T) {
	for _, tc := range []struct {
		name, id, attribute, want string
	}{
		{"group", thePortfolioID + "/group/" + theGroupID, "group_id", ""},
		{"user", thePortfolioID + "/user/alice@github", "login", ""},
		{"bad kind", thePortfolioID + "/team/x", "", "Invalid portfolio permission import ID"},
		{"sub-portfolio", "child/group/" + theGroupID, "", "is not a root portfolio"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, r := newFakePortfolioRoles(t, nil)
			resp := resource.ImportStateResponse{State: providertest.EmptyState(t, portfolioPermissionsSchema(t))}
			r.ImportState(t.Context(), resource.ImportStateRequest{ID: tc.id}, &resp)
			if tc.want != "" {
				providertest.AssertDiagnosticsContain(t, resp.Diagnostics, tc.want)
				return
			}
			var value types.String
			resp.Diagnostics.Append(resp.State.GetAttribute(t.Context(), path.Root(tc.attribute), &value)...)
			want := tc.id[strings.LastIndex(tc.id, "/")+1:]
			if resp.Diagnostics.HasError() || value.IsNull() || value.ValueString() != want {
				t.Errorf("%s = %s, want %s, diagnostics = %v", tc.attribute, value, want, resp.Diagnostics)
			}
		})
	}
}

func TestPortfolioPermissionsUpdate(t *testing.T) {
	f, r := newFakePortfolioRoles(t, map[string][]string{theGroupID: {"view"}})
	model := portfolioPermissions(thePortfolioID, theGroupID, "", "admin", "view")
	s := portfolioPermissionsSchema(t)
	plan := tfsdk.Plan{Schema: s, Raw: portfolioPermissionsState(t, model).Raw}
	state := portfolioPermissionsState(t, portfolioPermissions(thePortfolioID, theGroupID, "", "view"))
	resp := resource.UpdateResponse{State: state}
	r.Update(t.Context(), resource.UpdateRequest{Plan: plan, State: state}, &resp)
	if resp.Diagnostics.HasError() || fmt.Sprint(roleSet(f, theGroupID)) != "[admin view]" {
		t.Errorf("roles = %v, diagnostics = %v", roleSet(f, theGroupID), resp.Diagnostics)
	}
}

// Each failed call stops the apply with the error of the call.
func TestPortfolioPermissionsAPIFailures(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	}))
	t.Cleanup(srv.Close)
	r := &portfolioPermissionsResource{portfolioMapper: portfolioMapper{client: providertest.NewCloudClient(srv)}}
	model := portfolioPermissions(thePortfolioID, theGroupID, "", "view")
	providertest.AssertDiagnosticsContain(t, createPortfolioPermissions(t, r, model).Diagnostics, "Cannot read the portfolio "+thePortfolioID)

	state := portfolioPermissionsState(t, model)
	readResp := resource.ReadResponse{State: state}
	r.Read(t.Context(), resource.ReadRequest{State: state}, &readResp)
	providertest.AssertDiagnosticsContain(t, readResp.Diagnostics, "Cannot read the portfolio roles")
	var deleteResp resource.DeleteResponse
	r.Delete(t.Context(), resource.DeleteRequest{State: state}, &deleteResp)
	providertest.AssertDiagnosticsContain(t, deleteResp.Diagnostics, "Cannot read the portfolio roles")
}

// The server decides if another user has admin, also through a group, so
// the provider does not check it. The provider refuses a removal of admin
// that can lock out the token user, before any write.
func TestPortfolioPermissionsCheckAdminBeforeWrites(t *testing.T) {
	model := portfolioPermissions(thePortfolioID, "", "alice", "edit", "view")
	f, r := newFakePortfolioRoles(t, map[string][]string{theUserID: {"admin", "edit"}})
	if resp := createPortfolioPermissions(t, r, model); resp.Diagnostics.HasError() ||
		fmt.Sprint(roleSet(f, theUserID)) != "[edit view]" {
		t.Errorf("roles = %v, diagnostics = %v; want the handoff", roleSet(f, theUserID), resp.Diagnostics)
	}

	f.self = "alice"
	f.grant(theUserID, "admin")
	resp := createPortfolioPermissions(t, r, model)
	providertest.AssertDiagnosticsContain(t, resp.Diagnostics, "The token user cannot remove its own admin role")
	if got := fmt.Sprint(roleSet(f, theUserID)); got != "[admin edit view]" {
		t.Errorf("roles = %s; want no change", got)
	}

	// Without a direct admin role, the token user can have admin only
	// through the group.
	f.self = "token-user"
	f.grant(theGroupID, "admin")
	group := portfolioPermissions(thePortfolioID, theGroupID, "", "view")
	resp = createPortfolioPermissions(t, r, group)
	providertest.AssertDiagnosticsContain(t, resp.Diagnostics, "The token user can lose admin")
	if got := fmt.Sprint(roleSet(f, theGroupID)); got != "[admin]" {
		t.Errorf("group roles = %s; want no change", got)
	}
	f.grant(tokenUserID, "admin")
	if resp := createPortfolioPermissions(t, r, group); resp.Diagnostics.HasError() || fmt.Sprint(roleSet(f, theGroupID)) != "[view]" {
		t.Errorf("group roles = %v, diagnostics = %v", roleSet(f, theGroupID), resp.Diagnostics)
	}
}

// When a write fails after an earlier write, the error tells how to recover.
func TestPortfolioPermissionsPartialWrite(t *testing.T) {
	model := portfolioPermissions(thePortfolioID, "", "alice", "edit", "view")
	f, r := newFakePortfolioRoles(t, map[string][]string{theUserID: {"admin", "edit"}, "other-admin": {"admin"}})
	f.lastAdmin = true
	resp := createPortfolioPermissions(t, r, model)
	providertest.AssertDiagnosticsContain(t, resp.Diagnostics, "import it with the ID "+thePortfolioID+"/user/alice")
	if got := fmt.Sprint(roleSet(f, theUserID)); got != "[admin edit view]" {
		t.Errorf("roles = %s, want the added view", got)
	}
}
