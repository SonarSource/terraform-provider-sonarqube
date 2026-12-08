package cloud

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/SonarSource/terraform-provider-sonarqube/internal/client"
	"github.com/SonarSource/terraform-provider-sonarqube/internal/provider/providertest"
)

const thePortfolioID = "00000000-0000-4000-8000-0000000000f1"

// fakePortfolios holds one portfolio of the enterprise "e", and answers the
// lookups of answerPortfolioLookups. A nil portfolio answers 404. Each write
// body is kept by "METHOD path".
type fakePortfolios struct {
	portfolio  map[string]any
	list       string
	createCode int
	// hierarchy, when set, is the response of the hierarchy PUT. Otherwise
	// the response is the request, with an ID for each new sub-portfolio.
	hierarchy string
	// afterWrite, when set, replaces portfolio after the hierarchy PUT.
	afterWrite map[string]any
	// noHierarchy answers 404 for the tree, as for an enterprise without
	// sub-portfolios.
	noHierarchy bool
	bodies      map[string]map[string]any
}

func newFakePortfolios(t *testing.T) (*fakePortfolios, *portfolioResource) {
	t.Helper()
	f := &fakePortfolios{createCode: http.StatusCreated, bodies: map[string]map[string]any{}}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			var body map[string]any
			raw, _ := io.ReadAll(r.Body)
			json.Unmarshal(raw, &body)
			f.bodies[r.Method+" "+r.URL.Path] = body
		}
		f.serve(w, r)
	}))
	t.Cleanup(srv.Close)
	return f, &portfolioResource{portfolioMapper{client: providertest.NewCloudClient(srv)}}
}

func (f *fakePortfolios) serve(w http.ResponseWriter, r *http.Request) {
	one := portfoliosPath + "/" + thePortfolioID
	switch {
	case r.URL.Path == enterprisePath+"/e":
		fmt.Fprint(w, `{"id":"e","key":"my-enterprise","name":"n"}`)
	case r.URL.Path == portfoliosPath && r.Method == http.MethodGet && f.list != "":
		fmt.Fprint(w, f.list)
	case r.URL.Path == portfoliosPath && r.Method == http.MethodPost:
		w.WriteHeader(f.createCode)
		fmt.Fprintf(w, `{"id":%q}`, thePortfolioID)
	case r.URL.Path == hierarchyPath && f.noHierarchy:
		w.WriteHeader(http.StatusNotFound)
		fmt.Fprint(w, `{"message":"Portfolio Hierarchy is not yet implemented."}`)
	case r.URL.Path == hierarchyPath && r.Method == http.MethodPut && f.hierarchy != "":
		if f.afterWrite != nil {
			f.portfolio = f.afterWrite
		}
		fmt.Fprint(w, f.hierarchy)
	case r.URL.Path == hierarchyPath && r.Method == http.MethodPut:
		raw, _ := json.Marshal(f.bodies["PUT "+hierarchyPath])
		var response map[string]any
		json.Unmarshal(raw, &response)
		addIDs(response)
		json.NewEncoder(w).Encode(response)
	case r.URL.Path == portfoliosPath+"/not-a-uuid":
		w.WriteHeader(http.StatusBadRequest)
		fmt.Fprint(w, `{"message":"Invalid UUID string: not-a-uuid"}`)
	case r.URL.Path == one && f.noHierarchy && r.URL.Query().Get("includeChildren") == "true":
		w.WriteHeader(http.StatusNotFound)
		fmt.Fprint(w, `{"message":"not found"}`)
	case r.URL.Path == one && f.portfolio != nil:
		if r.Method == http.MethodGet {
			json.NewEncoder(w).Encode(f.portfolio)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	case strings.HasPrefix(r.URL.Path, portfoliosPath), strings.HasPrefix(r.URL.Path, enterprisePath):
		w.WriteHeader(http.StatusNotFound)
		fmt.Fprint(w, `{"message":"not found"}`)
	default:
		answerPortfolioLookups(w, r)
	}
}

const (
	portfoliosPath = "/enterprises/portfolios"
	hierarchyPath  = "/enterprises/portfolio-hierarchies/" + thePortfolioID
)

// addIDs gives each new sub-portfolio of a hierarchy body the ID new-<name>.
func addIDs(node map[string]any) {
	children, _ := node["children"].([]any)
	for _, child := range children {
		c := child.(map[string]any)
		if c["id"] == nil {
			c["id"] = "new-" + c["name"].(string)
		}
		addIDs(c)
	}
}

func portfolioSchema(t *testing.T) schema.Schema {
	t.Helper()
	var resp resource.SchemaResponse
	NewPortfolioResource().Schema(t.Context(), resource.SchemaRequest{}, &resp)
	return resp.Schema
}

func portfolioPlan(t *testing.T, model portfolioModel) tfsdk.Plan {
	t.Helper()
	plan := tfsdk.Plan{Schema: portfolioSchema(t), Raw: providertest.EmptyState(t, portfolioSchema(t)).Raw}
	if d := plan.Set(t.Context(), &model); d.HasError() {
		t.Fatal(d)
	}
	return plan
}

func portfolioState(t *testing.T, model portfolioModel) tfsdk.State {
	t.Helper()
	state := providertest.EmptyState(t, portfolioSchema(t))
	if d := state.Set(t.Context(), &model); d.HasError() {
		t.Fatal(d)
	}
	return state
}

func projectsSet(entries ...[2]string) types.Set {
	values := make([]attr.Value, len(entries))
	for i, e := range entries {
		branch := types.StringNull()
		if e[1] != "" {
			branch = types.StringValue(e[1])
		}
		values[i] = types.ObjectValueMust(portfolioProjectType.AttrTypes, map[string]attr.Value{"key": types.StringValue(e[0]), "branch": branch})
	}
	return types.SetValueMust(portfolioProjectType, values)
}

func TestPortfolioCreateSendsTheBranchIDs(t *testing.T) {
	f, r := newFakePortfolios(t)
	model := nullPortfolioModel()
	model.Projects = projectsSet([2]string{"project-a", ""}, [2]string{"project-b", "release"})
	resp := resource.CreateResponse{State: providertest.EmptyState(t, portfolioSchema(t))}
	r.Create(t.Context(), resource.CreateRequest{Plan: portfolioPlan(t, model)}, &resp)
	if resp.Diagnostics.HasError() {
		t.Fatal(resp.Diagnostics)
	}
	body := f.bodies["POST "+portfoliosPath]
	if body["enterpriseId"] != "e" || body["selection"] != "projects" || fmt.Sprint(body["projects"]) !=
		fmt.Sprintf("[map[branchId:%s] map[branchId:%s]]", projectAID, releaseID) {
		t.Errorf("body = %v", body)
	}
	if got := providertest.ReadModel[portfolioModel](t, resp.State); got.ID.ValueString() != thePortfolioID {
		t.Errorf("id = %s", got.ID)
	}
}

func TestPortfolioCreateFailures(t *testing.T) {
	for _, tc := range []struct {
		name, want string
		change     func(*portfolioModel, *fakePortfolios)
	}{
		{"missing enterprise", "The enterprise other was not found", func(m *portfolioModel, _ *fakePortfolios) {
			m.EnterpriseID = types.StringValue("other")
		}},
		{"short-lived branch", "is not a long-lived branch", func(m *portfolioModel, _ *fakePortfolios) {
			m.Projects = projectsSet([2]string{"project-b", "feature"})
		}},
		{"missing project", "Project nope not found", func(m *portfolioModel, _ *fakePortfolios) {
			m.Projects = projectsSet([2]string{"nope", ""})
		}},
		{"server error", "The portfolio was possibly created", func(_ *portfolioModel, f *fakePortfolios) {
			f.createCode = http.StatusInternalServerError
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f, r := newFakePortfolios(t)
			model := nullPortfolioModel()
			tc.change(&model, f)
			resp := resource.CreateResponse{State: providertest.EmptyState(t, portfolioSchema(t))}
			r.Create(t.Context(), resource.CreateRequest{Plan: portfolioPlan(t, model)}, &resp)
			providertest.AssertDiagnosticsContain(t, resp.Diagnostics, tc.want)
			if _, posted := f.bodies["POST "+portfoliosPath]; posted && f.createCode == http.StatusCreated {
				t.Error("the provider created the portfolio after a failed check")
			}
		})
	}
}

func TestPortfolioReadMapsTheAutomaticMode(t *testing.T) {
	f, r := newFakePortfolios(t)
	f.portfolio = map[string]any{"id": thePortfolioID, "enterpriseId": "e", "name": "n", "description": "d",
		"selection": "tags", "tags": []string{"front"}, "branchKey": "dev"}
	model := nullPortfolioModel()
	model.ID = types.StringValue(thePortfolioID)
	resp := resource.ReadResponse{State: portfolioState(t, model)}
	r.Read(t.Context(), resource.ReadRequest{State: portfolioState(t, model)}, &resp)
	if resp.Diagnostics.HasError() {
		t.Fatal(resp.Diagnostics)
	}
	got := providertest.ReadModel[portfolioModel](t, resp.State)
	if got.Tags.String() != `["front"]` || got.Branch.ValueString() != "dev" || got.Description.ValueString() != "d" {
		t.Errorf("state = %+v", got)
	}
}

func TestPortfolioReadRemovesAMissingPortfolio(t *testing.T) {
	_, r := newFakePortfolios(t)
	model := nullPortfolioModel()
	model.ID = types.StringValue(thePortfolioID)
	resp := resource.ReadResponse{State: portfolioState(t, model)}
	r.Read(t.Context(), resource.ReadRequest{State: portfolioState(t, model)}, &resp)
	if !resp.State.Raw.IsNull() || resp.Diagnostics.WarningsCount() != 1 {
		t.Errorf("state = %v, diagnostics = %v", resp.State.Raw, resp.Diagnostics)
	}
}

func TestPortfolioUpdateAndDelete(t *testing.T) {
	f, r := newFakePortfolios(t)
	f.portfolio = map[string]any{"id": thePortfolioID}
	model := nullPortfolioModel()
	model.ID = types.StringValue(thePortfolioID)
	model.Organizations = types.SetValueMust(types.StringType, []attr.Value{types.StringValue("my-org")})
	state := portfolioState(t, model)

	updateResp := resource.UpdateResponse{State: state}
	r.Update(t.Context(), resource.UpdateRequest{Plan: portfolioPlan(t, model), State: state}, &updateResp)
	if updateResp.Diagnostics.HasError() {
		t.Fatal(updateResp.Diagnostics)
	}
	body := f.bodies["PATCH "+portfoliosPath+"/"+thePortfolioID]
	if body["selection"] != "organizations" || body["branchKey"] != "" || fmt.Sprint(body["organizationIds"]) != "["+providertest.FakeOrganizationUUID+"]" {
		t.Errorf("body = %v", body)
	}

	var deleteResp resource.DeleteResponse
	r.Delete(t.Context(), resource.DeleteRequest{State: state}, &deleteResp)
	if _, deleted := f.bodies["DELETE "+portfoliosPath+"/"+thePortfolioID]; !deleted || deleteResp.Diagnostics.HasError() {
		t.Errorf("deleted = %v, diagnostics = %v", deleted, deleteResp.Diagnostics)
	}
}

const hiddenProjectID = "00000000-0000-4000-8000-0000000000c1"

// The project lookup does not find a project that the token user cannot
// browse. Read warns, and an update keeps its branch selected.
func TestPortfolioKeepsHiddenProjects(t *testing.T) {
	f, r := newFakePortfolios(t)
	f.portfolio = map[string]any{"id": thePortfolioID, "enterpriseId": "e", "name": "n", "selection": "projects",
		"projects": []map[string]string{{"id": projectAID, "branchId": projectAID}, {"id": hiddenProjectID, "branchId": "hidden-branch"},
			{"id": hiddenProjectID, "branchId": "hidden-release"}}}
	model := nullPortfolioModel()
	model.ID = types.StringValue(thePortfolioID)
	model.Projects = projectsSet([2]string{"project-a", ""})
	state := portfolioState(t, model)

	readResp := resource.ReadResponse{State: state}
	r.Read(t.Context(), resource.ReadRequest{State: state}, &readResp)
	warnings := readResp.Diagnostics.Warnings()
	if readResp.Diagnostics.HasError() || len(warnings) != 1 || !strings.Contains(warnings[0].Summary(), "selects 1 projects that the token user cannot browse") {
		t.Fatalf("diagnostics = %v, want the warning about a hidden project", readResp.Diagnostics)
	}
	if got := providertest.ReadModel[portfolioModel](t, readResp.State).Projects; !got.Equal(model.Projects) {
		t.Errorf("projects = %v, want only project-a", got)
	}

	updateResp := resource.UpdateResponse{State: state}
	r.Update(t.Context(), resource.UpdateRequest{Plan: portfolioPlan(t, model), State: state}, &updateResp)
	if updateResp.Diagnostics.HasError() {
		t.Fatal(updateResp.Diagnostics)
	}
	body := f.bodies["PATCH "+portfoliosPath+"/"+thePortfolioID]
	if got := fmt.Sprint(body["projects"]); got != fmt.Sprintf("[map[branchId:%s] map[branchId:hidden-branch] map[branchId:hidden-release]]", projectAID) {
		t.Errorf("projects = %s, want project-a and the hidden branch", got)
	}
}

// When the token user can browse none of the selected projects, the state has
// no selection. An update that keeps no selection must not clear it.
func TestPortfolioKeepsOnlyHiddenProjects(t *testing.T) {
	f, r := newFakePortfolios(t)
	f.portfolio = map[string]any{"id": thePortfolioID, "enterpriseId": "e", "name": "n", "selection": "projects",
		"projects": []map[string]string{{"id": hiddenProjectID, "branchId": "hidden-branch"}}}
	model := nullPortfolioModel()
	model.ID = types.StringValue(thePortfolioID)
	state := portfolioState(t, model)

	readResp := resource.ReadResponse{State: state}
	r.Read(t.Context(), resource.ReadRequest{State: state}, &readResp)
	if readResp.Diagnostics.HasError() || len(readResp.Diagnostics.Warnings()) != 1 {
		t.Fatalf("diagnostics = %v, want the warning about a hidden project", readResp.Diagnostics)
	}
	if got := providertest.ReadModel[portfolioModel](t, readResp.State).Projects; !got.IsNull() {
		t.Errorf("projects = %v, want null", got)
	}

	plan := model
	plan.Description = types.StringValue("new")
	updateResp := resource.UpdateResponse{State: state}
	r.Update(t.Context(), resource.UpdateRequest{Plan: portfolioPlan(t, plan), State: readResp.State}, &updateResp)
	if updateResp.Diagnostics.HasError() {
		t.Fatal(updateResp.Diagnostics)
	}
	body := f.bodies["PATCH "+portfoliosPath+"/"+thePortfolioID]
	if body["selection"] != "projects" || fmt.Sprint(body["projects"]) != "[map[branchId:hidden-branch]]" {
		t.Errorf("selection = %v, projects = %v, want the hidden branch", body["selection"], body["projects"])
	}

	// A visible project that is not in the state shows that the state is old,
	// also when the token user can now browse all the selected projects.
	for name, projects := range map[string][]map[string]string{
		"some visible": {{"id": projectAID, "branchId": projectAID}, {"id": hiddenProjectID, "branchId": "hidden-branch"}},
		"all visible":  {{"id": projectAID, "branchId": projectAID}},
	} {
		t.Run(name, func(t *testing.T) {
			f.portfolio["projects"] = projects
			delete(f.bodies, "PATCH "+portfoliosPath+"/"+thePortfolioID)
			resp := resource.UpdateResponse{State: state}
			r.Update(t.Context(), resource.UpdateRequest{Plan: portfolioPlan(t, plan), State: readResp.State}, &resp)
			providertest.AssertDiagnosticsContain(t, resp.Diagnostics, "Run terraform plan again")
			if _, sent := f.bodies["PATCH "+portfoliosPath+"/"+thePortfolioID]; sent {
				t.Error("the update was sent")
			}
		})
	}
}

func TestPortfolioImport(t *testing.T) {
	for _, tc := range []struct {
		name, id, want string
		parent         any
	}{
		{"root", thePortfolioID, "", nil},
		{"child", thePortfolioID, "Use the root portfolio root-id instead", "parent-id"},
		{"not a UUID", "not-a-uuid", "Invalid portfolio ID not-a-uuid", nil},
		{"missing", "00000000-0000-4000-8000-000000000000", "not found", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f, r := newFakePortfolios(t)
			f.portfolio = map[string]any{"id": thePortfolioID, "enterpriseId": "e", "rootPortfolioId": "root-id", "parentPortfolioId": tc.parent}
			resp := resource.ImportStateResponse{State: providertest.EmptyState(t, portfolioSchema(t))}
			r.ImportState(t.Context(), resource.ImportStateRequest{ID: tc.id}, &resp)
			if tc.want != "" {
				providertest.AssertDiagnosticsContain(t, resp.Diagnostics, tc.want)
				return
			}
			var enterprise types.String
			resp.State.GetAttribute(t.Context(), path.Root("enterprise_id"), &enterprise)
			if resp.Diagnostics.HasError() || enterprise.ValueString() != "e" {
				t.Errorf("enterprise_id = %s, diagnostics = %v", enterprise, resp.Diagnostics)
			}
		})
	}
}

func TestPortfolioConfigChecks(t *testing.T) {
	duplicate := nullPortfolioModel()
	duplicate.Projects = projectsSet([2]string{"project-a", ""}, [2]string{"project-a", "release"})
	twoModes := nullPortfolioModel()
	twoModes.Tags = types.SetValueMust(types.StringType, []attr.Value{types.StringValue("front")})
	twoModes.RegularExpression = types.StringValue("^a")
	for _, tc := range []struct {
		name  string
		model portfolioModel
		want  string
	}{
		{"one branch for each project", duplicate, "Project project-a is selected more than once"},
		{"one mode", twoModes, "More than one selection mode"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			config := tfsdk.Config{Schema: portfolioSchema(t), Raw: portfolioPlan(t, tc.model).Raw}
			var resp resource.ValidateConfigResponse
			(&portfolioResource{}).ValidateConfig(t.Context(), resource.ValidateConfigRequest{Config: config}, &resp)
			providertest.AssertDiagnosticsContain(t, resp.Diagnostics, tc.want)
		})
	}
}

func TestPortfolioUpdateOfADeletedPortfolioFails(t *testing.T) {
	_, r := newFakePortfolios(t)
	model := nullPortfolioModel()
	model.ID = types.StringValue(thePortfolioID)
	state := portfolioState(t, model)
	resp := resource.UpdateResponse{State: state}
	r.Update(t.Context(), resource.UpdateRequest{Plan: portfolioPlan(t, model), State: state}, &resp)
	providertest.AssertDiagnosticsContain(t, resp.Diagnostics, "Cannot update the portfolio")
}

// newFailingPortfolios answers each request with status.
func newFailingPortfolios(t *testing.T, status int) *portfolioResource {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(status)
		fmt.Fprint(w, `{"message":"failure"}`)
	}))
	t.Cleanup(srv.Close)
	return &portfolioResource{portfolioMapper{client: providertest.NewCloudClient(srv)}}
}

// Each operation turns a failed API call into an error, and changes nothing.
func TestPortfolioAPIFailures(t *testing.T) {
	r := newFailingPortfolios(t, http.StatusInternalServerError)
	model := nullPortfolioModel()
	model.ID = types.StringValue(thePortfolioID)
	model.Projects = projectsSet([2]string{"project-a", ""})
	state := portfolioState(t, model)

	createResp := resource.CreateResponse{State: providertest.EmptyState(t, portfolioSchema(t))}
	r.Create(t.Context(), resource.CreateRequest{Plan: portfolioPlan(t, model)}, &createResp)
	providertest.AssertDiagnosticsContain(t, createResp.Diagnostics, "Cannot read the enterprise e")

	readResp := resource.ReadResponse{State: state}
	r.Read(t.Context(), resource.ReadRequest{State: state}, &readResp)
	providertest.AssertDiagnosticsContain(t, readResp.Diagnostics, "Cannot read the portfolio")

	updateResp := resource.UpdateResponse{State: state}
	r.Update(t.Context(), resource.UpdateRequest{Plan: portfolioPlan(t, model), State: state}, &updateResp)
	providertest.AssertDiagnosticsContain(t, updateResp.Diagnostics, "Cannot read the projects of the portfolio")

	var deleteResp resource.DeleteResponse
	r.Delete(t.Context(), resource.DeleteRequest{State: state}, &deleteResp)
	providertest.AssertDiagnosticsContain(t, deleteResp.Diagnostics, "Cannot delete the portfolio")

	importResp := resource.ImportStateResponse{State: providertest.EmptyState(t, portfolioSchema(t))}
	r.ImportState(t.Context(), resource.ImportStateRequest{ID: thePortfolioID}, &importResp)
	providertest.AssertDiagnosticsContain(t, importResp.Diagnostics, "Cannot read the portfolio")

	if !createResp.State.Raw.IsNull() || !importResp.State.Raw.IsNull() {
		t.Error("a failed create or import set the state")
	}
	if !readResp.State.Raw.Equal(state.Raw) || !updateResp.State.Raw.Equal(state.Raw) {
		t.Error("a failed read or update changed the state")
	}
}

func TestPortfolioLookupFailures(t *testing.T) {
	r := newFailingPortfolios(t, http.StatusInternalServerError)
	organizations := types.SetValueMust(types.StringType, []attr.Value{types.StringValue("my-org")})
	for _, tc := range []struct {
		name, want string
		call       func(*diag.Diagnostics)
	}{
		{"branches", "Cannot read the branches of the project project-a", func(d *diag.Diagnostics) {
			r.findBranch(t.Context(), "project-a", types.StringNull(), path.Root("projects"), d)
		}},
		{"enterprise organizations", "Cannot read the organizations of the enterprise e", func(d *diag.Diagnostics) {
			r.organizationIDs(t.Context(), "e", organizations, path.Root("organizations"), d)
		}},
		{"selected projects", "Cannot read the projects of the portfolio", func(d *diag.Diagnostics) {
			r.projectEntries(t.Context(), []client.PortfolioProject{{ProjectID: projectAID, BranchID: projectAID}}, nil, d)
		}},
		{"selected organizations", "Cannot read the organizations of the portfolio", func(d *diag.Diagnostics) {
			r.organizationKeys(t.Context(), []string{providertest.FakeOrganizationUUID}, d)
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var diagnostics diag.Diagnostics
			tc.call(&diagnostics)
			providertest.AssertDiagnosticsContain(t, diagnostics, tc.want)
		})
	}
}

func TestPortfolioCreateOfAnAutomaticMode(t *testing.T) {
	tags := nullPortfolioModel()
	tags.Tags = types.SetValueMust(types.StringType, []attr.Value{types.StringValue("front")})
	regex := nullPortfolioModel()
	regex.RegularExpression, regex.Branch = types.StringValue("^a"), types.StringValue("dev")
	for _, tc := range []struct {
		name  string
		model portfolioModel
		want  string
	}{
		{"tags", tags, "map[description: enterpriseId:e isDraft:false name:n selection:tags tags:[front]]"},
		{"regex", regex, "map[branchKey:dev description: enterpriseId:e isDraft:false name:n regularExpression:^a selection:regex]"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f, r := newFakePortfolios(t)
			resp := resource.CreateResponse{State: providertest.EmptyState(t, portfolioSchema(t))}
			r.Create(t.Context(), resource.CreateRequest{Plan: portfolioPlan(t, tc.model)}, &resp)
			if got := fmt.Sprint(f.bodies["POST "+portfoliosPath]); resp.Diagnostics.HasError() || got != tc.want {
				t.Errorf("body = %s, diagnostics = %v", got, resp.Diagnostics)
			}
		})
	}
}

func TestPortfolioCreateRefusedOrWithoutID(t *testing.T) {
	for _, tc := range []struct {
		name, body, want string
		status           int
	}{
		{"forbidden", `{"message":"forbidden"}`, "needs a user token", http.StatusForbidden},
		{"no id", `{}`, "the API returned no portfolio ID", http.StatusCreated},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method == http.MethodPost {
					w.WriteHeader(tc.status)
					fmt.Fprint(w, tc.body)
					return
				}
				fmt.Fprint(w, `{"id":"e"}`)
			}))
			t.Cleanup(srv.Close)
			r := &portfolioResource{portfolioMapper{client: providertest.NewCloudClient(srv)}}
			resp := resource.CreateResponse{State: providertest.EmptyState(t, portfolioSchema(t))}
			r.Create(t.Context(), resource.CreateRequest{Plan: portfolioPlan(t, nullPortfolioModel())}, &resp)
			providertest.AssertDiagnosticsContain(t, resp.Diagnostics, tc.want)
		})
	}
}

func TestPortfolioReadOfOtherModes(t *testing.T) {
	for _, tc := range []struct {
		selection, want string
	}{
		{"regex", ""},
		{"future-mode", "Unknown portfolio selection"},
	} {
		t.Run(tc.selection, func(t *testing.T) {
			f, r := newFakePortfolios(t)
			f.portfolio = map[string]any{"id": thePortfolioID, "enterpriseId": "e", "name": "n",
				"selection": tc.selection, "regularExpression": "^a"}
			model := nullPortfolioModel()
			model.ID = types.StringValue(thePortfolioID)
			resp := resource.ReadResponse{State: portfolioState(t, model)}
			r.Read(t.Context(), resource.ReadRequest{State: portfolioState(t, model)}, &resp)
			if tc.want != "" {
				providertest.AssertDiagnosticsContain(t, resp.Diagnostics, tc.want)
				return
			}
			if got := providertest.ReadModel[portfolioModel](t, resp.State); got.RegularExpression.ValueString() != "^a" {
				t.Errorf("regular_expression = %s, diagnostics = %v", got.RegularExpression, resp.Diagnostics)
			}
		})
	}
}
