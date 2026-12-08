package cloud

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/SonarSource/terraform-provider-sonarqube/internal/client"
	"github.com/SonarSource/terraform-provider-sonarqube/internal/provider/providertest"
)

const (
	projectAID = "00000000-0000-4000-8000-0000000000a1"
	projectBID = "00000000-0000-4000-8000-0000000000b1"
	releaseID  = "00000000-0000-4000-8000-0000000000b2"
	deletedID  = "00000000-0000-4000-8000-0000000000c1"
)

// newFakePortfolioAPI answers the lookups of the portfolio resource.
func newFakePortfolioAPI(t *testing.T) *portfolioResource {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(answerPortfolioLookups))
	t.Cleanup(srv.Close)
	return &portfolioResource{portfolioMapper{client: providertest.NewCloudClient(srv)}}
}

// answerPortfolioLookups answers for two projects, their branches, and two
// organizations, of which only my-org is in the enterprise.
func answerPortfolioLookups(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	switch {
	case r.URL.Path == "/projects/projects":
		projects := []map[string]string{}
		for id, key := range map[string]string{projectAID: "project-a", projectBID: "project-b"} {
			if ids := q.Get("ids"); ids == "" || slices.Contains(strings.Split(ids, ","), id) {
				projects = append(projects, map[string]string{"id": id, "key": key, "organizationId": "o"})
			}
		}
		slices.SortFunc(projects, func(a, b map[string]string) int { return strings.Compare(a["key"], b["key"]) })
		json.NewEncoder(w).Encode(map[string]any{"projects": projects, "page": map[string]int{"total": len(projects)}})
	case r.URL.Path == "/api/project_branches/list" && q.Get("project") == "project-a":
		fmt.Fprintf(w, `{"branches":[{"branchId":%q,"name":"main","isMain":true,"type":"LONG"}]}`, projectAID)
	case r.URL.Path == "/api/project_branches/list" && q.Get("project") == "project-b":
		fmt.Fprintf(w, `{"branches":[{"branchId":%q,"name":"main","isMain":true,"type":"LONG"},`+
			`{"branchId":%q,"name":"release","type":"LONG"},{"branchId":"short-id","name":"feature","type":"SHORT"}]}`, projectBID, releaseID)
	case r.URL.Path == "/organizations/organizations" && (q.Get("organizationKey") == "my-org" || q.Get("ids") != ""):
		fmt.Fprintf(w, `[{"id":"org-legacy-id","uuidV4":%q,"key":"my-org"}]`, providertest.FakeOrganizationUUID)
	case r.URL.Path == "/organizations/organizations" && q.Get("organizationKey") == "other-org":
		fmt.Fprint(w, `[{"id":"other-legacy-id","uuidV4":"00000000-0000-4000-8000-0000000000d1","key":"other-org"}]`)
	case r.URL.Path == "/enterprises/enterprise-organizations":
		fmt.Fprint(w, `[{"enterpriseOrganizationId":"r1","enterpriseId":"e","organizationId":"org-legacy-id"}]`)
	default:
		w.WriteHeader(http.StatusNotFound)
		fmt.Fprint(w, `{"message":"not found"}`)
	}
}

func TestPortfolioFindBranch(t *testing.T) {
	r := newFakePortfolioAPI(t)
	for _, tc := range []struct {
		name, want, wantErr string
		branch              types.String
	}{
		{name: "main when null", branch: types.StringNull(), want: projectBID},
		{name: "long-lived", branch: types.StringValue("release"), want: releaseID},
		{name: "short-lived", branch: types.StringValue("feature"), wantErr: "is not a long-lived branch"},
		{name: "missing", branch: types.StringValue("nope"), wantErr: "Branch nope of the project project-b not found"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var diagnostics diag.Diagnostics
			branch, ok := r.findBranch(t.Context(), "project-b", tc.branch, path.Root("projects"), &diagnostics)
			if tc.wantErr != "" {
				providertest.AssertDiagnosticsContain(t, diagnostics, tc.wantErr)
				return
			}
			if !ok || branch.ID != tc.want {
				t.Errorf("findBranch() = %+v, %v, %v; want %s", branch, ok, diagnostics, tc.want)
			}
		})
	}
}

func TestPortfolioRefusesAnOrganizationOutsideTheEnterprise(t *testing.T) {
	r := newFakePortfolioAPI(t)
	var diagnostics diag.Diagnostics
	set := types.SetValueMust(types.StringType, []attr.Value{types.StringValue("my-org"), types.StringValue("other-org")})
	ids := r.organizationIDs(t.Context(), "e", set, path.Root("organizations"), &diagnostics)
	providertest.AssertDiagnosticsContain(t, diagnostics, "Organization other-org is not in the enterprise")
	if len(ids) != 1 || ids[0] != providertest.FakeOrganizationUUID {
		t.Errorf("ids = %v, want the UUIDv4 of my-org", ids)
	}
}

// A deleted project is left out, so the plan shows the change. A main branch
// that the state names keeps its name.
func TestPortfolioSetFromProjects(t *testing.T) {
	r := newFakePortfolioAPI(t)
	model := nullPortfolioModel()
	model.Projects = types.SetValueMust(portfolioProjectType, []attr.Value{
		types.ObjectValueMust(portfolioProjectType.AttrTypes, map[string]attr.Value{"key": types.StringValue("project-a"), "branch": types.StringValue("main")}),
	})
	var diagnostics diag.Diagnostics
	r.setFrom(t.Context(), &model, &client.Portfolio{
		ID: "p", EnterpriseID: "e", Name: "n", Selection: client.PortfolioSelectionProjects,
		Projects: []client.PortfolioProject{
			{ProjectID: projectAID, BranchID: projectAID},
			{ProjectID: projectBID, BranchID: releaseID},
			{ProjectID: deletedID, BranchID: deletedID},
		},
	}, model, &diagnostics)
	if diagnostics.HasError() {
		t.Fatal(diagnostics)
	}
	var entries []portfolioProjectModel
	model.Projects.ElementsAs(t.Context(), &entries, false)
	got := map[string]string{}
	for _, entry := range entries {
		got[entry.Key.ValueString()] = entry.Branch.String()
	}
	want := map[string]string{"project-a": `"main"`, "project-b": `"release"`}
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Errorf("projects = %v, want %v", got, want)
	}
}

func TestPortfolioSetFromImportLeavesTheMainBranchNull(t *testing.T) {
	r := newFakePortfolioAPI(t)
	model := nullPortfolioModel()
	var diagnostics diag.Diagnostics
	r.setFrom(t.Context(), &model, &client.Portfolio{Selection: client.PortfolioSelectionProjects,
		Projects: []client.PortfolioProject{{ProjectID: projectAID, BranchID: projectAID}}}, nullPortfolioModel(), &diagnostics)
	var entries []portfolioProjectModel
	model.Projects.ElementsAs(t.Context(), &entries, false)
	if len(entries) != 1 || !entries[0].Branch.IsNull() {
		t.Errorf("projects = %v, want project-a with a null branch", entries)
	}
}

func TestPortfolioSetFromOrganizations(t *testing.T) {
	r := newFakePortfolioAPI(t)
	model := nullPortfolioModel()
	var diagnostics diag.Diagnostics
	r.setFrom(t.Context(), &model, &client.Portfolio{Selection: client.PortfolioSelectionOrganizations,
		OrganizationIDs: []string{providertest.FakeOrganizationUUID}, BranchKey: "dev"}, nullPortfolioModel(), &diagnostics)
	if diagnostics.HasError() {
		t.Fatal(diagnostics)
	}
	if model.Organizations.String() != `["my-org"]` || model.Branch.ValueString() != "dev" || !model.Projects.IsNull() {
		t.Errorf("organizations = %s, branch = %s, projects = %s", model.Organizations, model.Branch, model.Projects)
	}
}

func TestPortfolioBranchNeedsAnAutomaticMode(t *testing.T) {
	var schemaResp resource.SchemaResponse
	NewPortfolioResource().Schema(t.Context(), resource.SchemaRequest{}, &schemaResp)
	config := tfsdk.Config{Schema: schemaResp.Schema, Raw: providertest.SchemaValue(t, schemaResp.Schema,
		map[string]string{"enterprise_id": "e", "name": "n", "branch": "dev"})}
	var resp resource.ValidateConfigResponse
	(&portfolioResource{}).ValidateConfig(t.Context(), resource.ValidateConfigRequest{Config: config}, &resp)
	providertest.AssertDiagnosticsContain(t, resp.Diagnostics, "branch needs tags, organizations or regular_expression")
}

func nullPortfolioModel() portfolioModel {
	return portfolioModel{
		ID: types.StringNull(), EnterpriseID: types.StringValue("e"), Name: types.StringValue("n"), Description: types.StringValue(""),
		portfolioSelectionModel: nullSelection(), SubPortfolios: types.MapNull(subPortfolioType),
	}
}

func nullSelection() portfolioSelectionModel {
	return portfolioSelectionModel{
		Projects: types.SetNull(portfolioProjectType), Tags: types.SetNull(types.StringType), Organizations: types.SetNull(types.StringType),
		RegularExpression: types.StringNull(), Branch: types.StringNull(),
	}
}
