package cloud

import (
	"fmt"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/SonarSource/terraform-provider-sonarqube/internal/provider/providertest"
)

// subEntry is a sub-portfolio without selection. An empty id is unknown, as
// in the plan of a new entry, and an empty parent is null.
func subEntry(id, parent, name string) subPortfolioModel {
	entry := subPortfolioModel{ID: types.StringUnknown(), Parent: types.StringNull(), Name: types.StringValue(name),
		Description: types.StringValue(""), portfolioSelectionModel: nullSelection()}
	if id != "" {
		entry.ID = types.StringValue(id)
	}
	if parent != "" {
		entry.Parent = types.StringValue(parent)
	}
	return entry
}

func subPortfolioMap(t *testing.T, entries map[string]subPortfolioModel) types.Map {
	t.Helper()
	value, d := types.MapValueFrom(t.Context(), subPortfolioType, entries)
	if d.HasError() {
		t.Fatal(d)
	}
	return value
}

func withSubPortfolios(t *testing.T, entries map[string]subPortfolioModel) portfolioModel {
	t.Helper()
	model := nullPortfolioModel()
	model.ID = types.StringValue(thePortfolioID)
	model.SubPortfolios = subPortfolioMap(t, entries)
	return model
}

func TestSubPortfolioConfigChecks(t *testing.T) {
	twoModes := subEntry("", "", "a")
	twoModes.Tags = types.SetValueMust(types.StringType, []attr.Value{types.StringValue("front")})
	twoModes.RegularExpression = types.StringValue("^a")
	branchOnly := subEntry("", "", "a")
	branchOnly.Branch = types.StringValue("dev")
	for _, tc := range []struct {
		name    string
		entries map[string]subPortfolioModel
		want    string
	}{
		{"unknown parent", map[string]subPortfolioModel{"a": subEntry("", "nope", "a")}, "Unknown parent nope"},
		{"cycle", map[string]subPortfolioModel{"a": subEntry("", "b", "a"), "b": subEntry("", "a", "b")}, "Sub-portfolio a is in a cycle of parents"},
		{"own parent", map[string]subPortfolioModel{"a": subEntry("", "a", "a")}, "Sub-portfolio a is in a cycle of parents"},
		{"chain to a cycle", map[string]subPortfolioModel{"a": subEntry("", "b", "a"), "b": subEntry("", "c", "b"), "c": subEntry("", "b", "c")},
			"Sub-portfolio b is in a cycle of parents"},
		{"two modes", map[string]subPortfolioModel{"a": twoModes}, "More than one selection mode"},
		{"branch without mode", map[string]subPortfolioModel{"a": branchOnly}, "branch needs tags, organizations or regular_expression"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			model := withSubPortfolios(t, tc.entries)
			config := tfsdk.Config{Schema: portfolioSchema(t), Raw: portfolioPlan(t, model).Raw}
			var resp resource.ValidateConfigResponse
			(&portfolioResource{}).ValidateConfig(t.Context(), resource.ValidateConfigRequest{Config: config}, &resp)
			providertest.AssertDiagnosticsContain(t, resp.Diagnostics, tc.want)
		})
	}
}

func TestPortfolioCreateWritesTheTree(t *testing.T) {
	f, r := newFakePortfolios(t)
	a := subEntry("", "", "A")
	a.Tags = types.SetValueMust(types.StringType, []attr.Value{types.StringValue("front")})
	model := withSubPortfolios(t, map[string]subPortfolioModel{"a": a, "b": subEntry("", "a", "B"), "c": subEntry("", "", "C")})
	model.ID = types.StringUnknown()
	resp := resource.CreateResponse{State: providertest.EmptyState(t, portfolioSchema(t))}
	r.Create(t.Context(), resource.CreateRequest{Plan: portfolioPlan(t, model)}, &resp)
	if resp.Diagnostics.HasError() {
		t.Fatal(resp.Diagnostics)
	}
	body := f.bodies["PUT "+hierarchyPath]
	if body["id"] != thePortfolioID || body["enterpriseId"] != "e" || body["isDraft"] != false ||
		fmt.Sprint(body["children"]) != "[map[children:[map[children:[] description: name:B selection:none]] description: name:A "+
			"selection:tags tags:[front]] map[children:[] description: name:C selection:none]]" {
		t.Errorf("body = %v", body)
	}
	got := subPortfolioEntries(t.Context(), providertest.ReadModel[portfolioModel](t, resp.State).SubPortfolios, &resp.Diagnostics)
	if got["a"].ID.ValueString() != "new-A" || got["b"].ID.ValueString() != "new-B" || got["c"].ID.ValueString() != "new-C" {
		t.Errorf("sub_portfolios = %v", got)
	}
}

func TestSubPortfolioCycleNamesOnlyItsMembers(t *testing.T) {
	model := withSubPortfolios(t, map[string]subPortfolioModel{"a": subEntry("", "b", "a"), "b": subEntry("", "c", "b"), "c": subEntry("", "b", "c")})
	config := tfsdk.Config{Schema: portfolioSchema(t), Raw: portfolioPlan(t, model).Raw}
	var resp resource.ValidateConfigResponse
	(&portfolioResource{}).ValidateConfig(t.Context(), resource.ValidateConfigRequest{Config: config}, &resp)
	if resp.Diagnostics.ErrorsCount() != 2 {
		t.Errorf("diagnostics = %v, want errors for b and c only", resp.Diagnostics)
	}
}

// Unknown modes can be null at apply time, so they do not conflict.
func TestPortfolioUnknownModesDoNotConflict(t *testing.T) {
	var diagnostics diag.Diagnostics
	s := nullSelection()
	s.Tags = types.SetUnknown(types.StringType)
	s.RegularExpression = types.StringUnknown()
	validateSelection(t.Context(), s, path.Empty(), &diagnostics)
	if diagnostics.HasError() {
		t.Error(diagnostics)
	}
}

// A parent can name an entry that is unknown during validation.
func TestSubPortfolioParentOfAnUnknownEntry(t *testing.T) {
	var diagnostics diag.Diagnostics
	value := types.MapValueMust(subPortfolioType, map[string]attr.Value{
		"a": types.ObjectUnknown(subPortfolioType.AttrTypes),
		"b": subPortfolioMap(t, map[string]subPortfolioModel{"b": subEntry("", "a", "B")}).Elements()["b"],
	})
	validateSubPortfolios(t.Context(), value, &diagnostics)
	if diagnostics.HasError() {
		t.Error(diagnostics)
	}
}

// A failed lookup of a sub-portfolio stops the create before the root is made.
func TestPortfolioCreateChecksTheTreeFirst(t *testing.T) {
	f, r := newFakePortfolios(t)
	a := subEntry("", "", "A")
	a.Projects = projectsSet([2]string{"unknown-project", ""})
	model := withSubPortfolios(t, map[string]subPortfolioModel{"a": a})
	model.ID = types.StringUnknown()
	resp := resource.CreateResponse{State: providertest.EmptyState(t, portfolioSchema(t))}
	r.Create(t.Context(), resource.CreateRequest{Plan: portfolioPlan(t, model)}, &resp)
	providertest.AssertDiagnosticsContain(t, resp.Diagnostics, "Project unknown-project not found")
	if _, created := f.bodies["POST "+portfoliosPath]; created {
		t.Error("the root portfolio was created")
	}
}

// When the response does not match the request, the state gets the tree that
// Read finds: a known sub-portfolio keeps its key.
func TestPortfolioUpdateWithAnUnexpectedResponse(t *testing.T) {
	f, r := newFakePortfolios(t)
	f.hierarchy = `{"children":[{"id":"id-a","name":"other"}]}`
	f.portfolio = map[string]any{"id": thePortfolioID, "enterpriseId": "e", "selection": "none", "children": []any{
		map[string]any{"id": "id-a", "name": "A", "selection": "none"},
	}}
	f.afterWrite = map[string]any{"id": thePortfolioID, "enterpriseId": "e", "selection": "none", "children": []any{
		map[string]any{"id": "id-a", "name": "A", "selection": "none"},
		map[string]any{"id": "id-n", "name": "N", "selection": "none"},
	}}
	model := withSubPortfolios(t, map[string]subPortfolioModel{"a": subEntry("id-a", "", "A"), "n": subEntry("", "", "N")})
	state := portfolioState(t, withSubPortfolios(t, map[string]subPortfolioModel{"a": subEntry("id-a", "", "A")}))
	resp := resource.UpdateResponse{State: state}
	r.Update(t.Context(), resource.UpdateRequest{Plan: portfolioPlan(t, model), State: state}, &resp)
	providertest.AssertDiagnosticsContain(t, resp.Diagnostics, "Unexpected response for the sub-portfolios")
	got := subPortfolioEntries(t.Context(), providertest.ReadModel[portfolioModel](t, resp.State).SubPortfolios, &resp.Diagnostics)
	if len(got) != 2 || got["a"].ID.ValueString() != "id-a" || got["id-n"].Name.ValueString() != "N" {
		t.Errorf("sub_portfolios = %v", got)
	}
}

// A failed write of the tree keeps the new root in the state, which
// Terraform then replaces.
func TestPortfolioCreateWithAFailedTree(t *testing.T) {
	f, r := newFakePortfolios(t)
	f.hierarchy = `{"children":[]}`
	model := withSubPortfolios(t, map[string]subPortfolioModel{"a": subEntry("", "", "A")})
	model.ID = types.StringUnknown()
	resp := resource.CreateResponse{State: providertest.EmptyState(t, portfolioSchema(t))}
	r.Create(t.Context(), resource.CreateRequest{Plan: portfolioPlan(t, model)}, &resp)
	providertest.AssertDiagnosticsContain(t, resp.Diagnostics, "Cannot read the sub-portfolios")
	got := providertest.ReadModel[portfolioModel](t, resp.State)
	if got.ID.ValueString() != thePortfolioID || len(got.SubPortfolios.Elements()) != 0 {
		t.Errorf("state = %+v", got)
	}
}

// A moved and renamed sub-portfolio sends its ID. Without sub_portfolios, a
// PATCH keeps the sub-portfolios.
func TestPortfolioUpdateOfTheTree(t *testing.T) {
	f, r := newFakePortfolios(t)
	f.portfolio = map[string]any{"id": thePortfolioID}
	plan := withSubPortfolios(t, map[string]subPortfolioModel{"a": subEntry("id-a", "", "A"), "b": subEntry("id-b", "a", "B2")})
	state := portfolioState(t, withSubPortfolios(t, map[string]subPortfolioModel{"a": subEntry("id-a", "", "A"), "b": subEntry("id-b", "", "B")}))
	resp := resource.UpdateResponse{State: state}
	r.Update(t.Context(), resource.UpdateRequest{Plan: portfolioPlan(t, plan), State: state}, &resp)
	if resp.Diagnostics.HasError() {
		t.Fatal(resp.Diagnostics)
	}
	if got := fmt.Sprint(f.bodies["PUT "+hierarchyPath]["children"]); got !=
		"[map[children:[map[children:[] description: id:id-b name:B2 selection:none]] description: id:id-a name:A selection:none]]" {
		t.Errorf("children = %s", got)
	}
	if _, patched := f.bodies["PATCH "+portfoliosPath+"/"+thePortfolioID]; patched {
		t.Error("the update sent a PATCH")
	}

	unmanaged := nullPortfolioModel()
	unmanaged.ID = types.StringValue(thePortfolioID)
	delete(f.bodies, "PUT "+hierarchyPath)
	r.Update(t.Context(), resource.UpdateRequest{Plan: portfolioPlan(t, unmanaged), State: state}, &resp)
	if _, put := f.bodies["PUT "+hierarchyPath]; put || resp.Diagnostics.HasError() {
		t.Errorf("put = %v, diagnostics = %v", put, resp.Diagnostics)
	}
}

func TestPortfolioUpdateOfTheTreeFails(t *testing.T) {
	r := newFailingPortfolios(t, 403)
	model := withSubPortfolios(t, map[string]subPortfolioModel{"a": subEntry("id-a", "", "A")})
	state := portfolioState(t, model)
	resp := resource.UpdateResponse{State: state}
	r.Update(t.Context(), resource.UpdateRequest{Plan: portfolioPlan(t, model), State: state}, &resp)
	// The update reads the tree before the write.
	providertest.AssertDiagnosticsContain(t, resp.Diagnostics, "Cannot read the sub-portfolios of the portfolio "+thePortfolioID)
}

// A known sub-portfolio keeps its key, and another one is keyed by its ID.
// A null sub_portfolios stays null.
func TestPortfolioReadOfTheTree(t *testing.T) {
	f, r := newFakePortfolios(t)
	f.portfolio = map[string]any{"id": thePortfolioID, "enterpriseId": "e", "name": "n", "selection": "none", "children": []any{
		map[string]any{"id": "id-a", "name": "A", "selection": "none", "children": []any{
			map[string]any{"id": "id-x", "name": "X", "selection": "regex", "regularExpression": "^x"},
		}},
	}}
	state := portfolioState(t, withSubPortfolios(t, map[string]subPortfolioModel{"a": subEntry("id-a", "", "A")}))
	resp := resource.ReadResponse{State: state}
	r.Read(t.Context(), resource.ReadRequest{State: state}, &resp)
	if resp.Diagnostics.HasError() {
		t.Fatal(resp.Diagnostics)
	}
	got := subPortfolioEntries(t.Context(), providertest.ReadModel[portfolioModel](t, resp.State).SubPortfolios, &resp.Diagnostics)
	if len(got) != 2 || got["a"].Name.ValueString() != "A" || !got["a"].Parent.IsNull() ||
		got["id-x"].Parent.ValueString() != "a" || got["id-x"].RegularExpression.ValueString() != "^x" {
		t.Errorf("sub_portfolios = %v", got)
	}

	unmanaged := nullPortfolioModel()
	unmanaged.ID = types.StringValue(thePortfolioID)
	resp = resource.ReadResponse{State: portfolioState(t, unmanaged)}
	r.Read(t.Context(), resource.ReadRequest{State: portfolioState(t, unmanaged)}, &resp)
	if got := providertest.ReadModel[portfolioModel](t, resp.State); !got.SubPortfolios.IsNull() {
		t.Errorf("sub_portfolios = %s, want null", got.SubPortfolios)
	}
}

// An import of a root with sub-portfolios makes Read fill sub_portfolios.
func TestPortfolioImportWithSubPortfolios(t *testing.T) {
	f, r := newFakePortfolios(t)
	f.portfolio = map[string]any{"id": thePortfolioID, "enterpriseId": "e", "rootPortfolioId": thePortfolioID,
		"children": []any{map[string]any{"id": "id-a", "name": "A", "selection": "none"}}}
	resp := resource.ImportStateResponse{State: providertest.EmptyState(t, portfolioSchema(t))}
	r.ImportState(t.Context(), resource.ImportStateRequest{ID: thePortfolioID}, &resp)
	var subPortfolios types.Map
	resp.State.GetAttribute(t.Context(), path.Root("sub_portfolios"), &subPortfolios)
	if resp.Diagnostics.HasError() || subPortfolios.IsNull() || len(subPortfolios.Elements()) != 0 {
		t.Errorf("sub_portfolios = %s, diagnostics = %v", subPortfolios, resp.Diagnostics)
	}
}

// A hierarchy write sends the draft status that it reads, because a write
// without it publishes a draft.
func TestPortfolioUpdateOfTheTreeKeepsTheDraft(t *testing.T) {
	f, r := newFakePortfolios(t)
	f.portfolio = map[string]any{"id": thePortfolioID, "isDraft": true}
	state := portfolioState(t, withSubPortfolios(t, map[string]subPortfolioModel{"a": subEntry("id-a", "", "A")}))
	resp := resource.UpdateResponse{State: state}
	r.Update(t.Context(), resource.UpdateRequest{Plan: portfolioPlan(t, withSubPortfolios(t,
		map[string]subPortfolioModel{"a": subEntry("id-a", "", "A2")})), State: state}, &resp)
	if resp.Diagnostics.HasError() || f.bodies["PUT "+hierarchyPath]["isDraft"] != true {
		t.Errorf("isDraft = %v, diagnostics = %v", f.bodies["PUT "+hierarchyPath]["isDraft"], resp.Diagnostics)
	}
}

// The hierarchy write keeps the projects of a sub-portfolio that the token
// user cannot browse.
func TestPortfolioUpdateOfTheTreeKeepsHiddenProjects(t *testing.T) {
	f, r := newFakePortfolios(t)
	f.portfolio = map[string]any{"id": thePortfolioID, "children": []any{map[string]any{"id": "id-a", "name": "A", "selection": "projects",
		"projects": []any{map[string]any{"id": projectAID, "branchId": projectAID}, map[string]any{"id": hiddenProjectID, "branchId": "hidden-branch"}}}}}
	entry := subEntry("id-a", "", "A")
	entry.Projects = projectsSet([2]string{"project-a", ""})
	model := withSubPortfolios(t, map[string]subPortfolioModel{"a": entry})
	state := portfolioState(t, model)
	resp := resource.UpdateResponse{State: state}
	r.Update(t.Context(), resource.UpdateRequest{Plan: portfolioPlan(t, model), State: state}, &resp)
	if resp.Diagnostics.HasError() {
		t.Fatal(resp.Diagnostics)
	}
	children, _ := f.bodies["PUT "+hierarchyPath]["children"].([]any)
	if len(children) != 1 || fmt.Sprint(children[0].(map[string]any)["projects"]) !=
		fmt.Sprintf("[map[branchId:%s] map[branchId:hidden-branch]]", projectAID) {
		t.Errorf("children = %v, want A with project-a and the hidden branch", children)
	}
}

// A sub-portfolio whose selected projects are all hidden has no selection in
// the state. A change elsewhere in the tree keeps its projects.
func TestPortfolioUpdateOfTheTreeKeepsOnlyHiddenProjects(t *testing.T) {
	f, r := newFakePortfolios(t)
	f.portfolio = map[string]any{"id": thePortfolioID, "children": []any{map[string]any{"id": "id-a", "name": "A", "selection": "projects",
		"projects": []any{map[string]any{"id": hiddenProjectID, "branchId": "hidden-branch"}}}}}
	state := portfolioState(t, withSubPortfolios(t, map[string]subPortfolioModel{"a": subEntry("id-a", "", "A")}))
	model := withSubPortfolios(t, map[string]subPortfolioModel{"a": subEntry("id-a", "", "A")})
	model.Description = types.StringValue("new")
	resp := resource.UpdateResponse{State: state}
	r.Update(t.Context(), resource.UpdateRequest{Plan: portfolioPlan(t, model), State: state}, &resp)
	if resp.Diagnostics.HasError() {
		t.Fatal(resp.Diagnostics)
	}
	children, _ := f.bodies["PUT "+hierarchyPath]["children"].([]any)
	if len(children) != 1 || children[0].(map[string]any)["selection"] != "projects" ||
		fmt.Sprint(children[0].(map[string]any)["projects"]) != "[map[branchId:hidden-branch]]" {
		t.Errorf("children = %v, want A with the hidden branch", children)
	}
}

// When the hidden project of a sub-portfolio becomes visible after the plan,
// the state is old, and the hierarchy write would clear the selection.
func TestPortfolioUpdateOfTheTreeRefusesAVisibleProject(t *testing.T) {
	f, r := newFakePortfolios(t)
	f.portfolio = map[string]any{"id": thePortfolioID, "children": []any{map[string]any{"id": "id-a", "name": "A", "selection": "projects",
		"projects": []any{map[string]any{"id": projectAID, "branchId": projectAID}}}}}
	state := portfolioState(t, withSubPortfolios(t, map[string]subPortfolioModel{"a": subEntry("id-a", "", "A")}))
	model := withSubPortfolios(t, map[string]subPortfolioModel{"a": subEntry("id-a", "", "A")})
	model.Name = types.StringValue("renamed")
	resp := resource.UpdateResponse{State: state}
	r.Update(t.Context(), resource.UpdateRequest{Plan: portfolioPlan(t, model), State: state}, &resp)
	providertest.AssertDiagnosticsContain(t, resp.Diagnostics, "Run terraform plan again")
	if _, sent := f.bodies["PUT "+hierarchyPath]; sent {
		t.Error("the hierarchy was written")
	}
}

// A sub-portfolio that was made after the plan is not in the state, and the
// hierarchy write would delete it.
func TestPortfolioUpdateRefusesANewSubPortfolio(t *testing.T) {
	f, r := newFakePortfolios(t)
	f.portfolio = map[string]any{"id": thePortfolioID, "children": []any{
		map[string]any{"id": "id-a", "name": "A", "selection": "none",
			"children": []any{map[string]any{"id": "id-x", "name": "X", "selection": "none"}}}}}
	state := portfolioState(t, withSubPortfolios(t, map[string]subPortfolioModel{"a": subEntry("id-a", "", "A")}))
	model := withSubPortfolios(t, map[string]subPortfolioModel{"a": subEntry("id-a", "", "A")})
	model.Name = types.StringValue("renamed")
	resp := resource.UpdateResponse{State: state}
	r.Update(t.Context(), resource.UpdateRequest{Plan: portfolioPlan(t, model), State: state}, &resp)
	providertest.AssertDiagnosticsContain(t, resp.Diagnostics, "the update would delete them: X")
	if _, sent := f.bodies["PUT "+hierarchyPath]; sent {
		t.Error("the hierarchy was written")
	}
}

// The tree read answers 404 when the enterprise does not have sub-portfolios.
// A portfolio without sub_portfolios does not need the tree.
func TestPortfolioWithoutHierarchy(t *testing.T) {
	f, r := newFakePortfolios(t)
	f.noHierarchy = true
	f.portfolio = map[string]any{"id": thePortfolioID, "enterpriseId": "e", "rootPortfolioId": thePortfolioID, "name": "n", "selection": "none"}
	unmanaged := nullPortfolioModel()
	unmanaged.ID = types.StringValue(thePortfolioID)
	managed := withSubPortfolios(t, map[string]subPortfolioModel{"a": subEntry("id-a", "", "A")})

	readResp := resource.ReadResponse{State: portfolioState(t, unmanaged)}
	r.Read(t.Context(), resource.ReadRequest{State: portfolioState(t, unmanaged)}, &readResp)
	if readResp.Diagnostics.HasError() || readResp.State.Raw.IsNull() {
		t.Errorf("read without sub_portfolios: removed = %v, diagnostics = %v", readResp.State.Raw.IsNull(), readResp.Diagnostics)
	}

	readResp = resource.ReadResponse{State: portfolioState(t, managed)}
	r.Read(t.Context(), resource.ReadRequest{State: portfolioState(t, managed)}, &readResp)
	providertest.AssertDiagnosticsContain(t, readResp.Diagnostics, "the enterprise does not have sub-portfolios")
	if readResp.State.Raw.IsNull() {
		t.Error("the read removed a portfolio that exists")
	}

	importResp := resource.ImportStateResponse{State: providertest.EmptyState(t, portfolioSchema(t))}
	r.ImportState(t.Context(), resource.ImportStateRequest{ID: thePortfolioID}, &importResp)
	var subPortfolios types.Map
	importResp.State.GetAttribute(t.Context(), path.Root("sub_portfolios"), &subPortfolios)
	if importResp.Diagnostics.HasError() || !subPortfolios.IsNull() {
		t.Errorf("import: sub_portfolios = %s, diagnostics = %v", subPortfolios, importResp.Diagnostics)
	}

	if dsResp := readPortfolioDataSource(t, r, map[string]string{"id": thePortfolioID}); dsResp.Diagnostics.HasError() {
		t.Errorf("data source: %v", dsResp.Diagnostics)
	}

	planResp := resource.ModifyPlanResponse{Plan: portfolioPlan(t, managed)}
	r.ModifyPlan(t.Context(), resource.ModifyPlanRequest{State: portfolioState(t, unmanaged), Plan: portfolioPlan(t, managed)}, &planResp)
	providertest.AssertDiagnosticsContain(t, planResp.Diagnostics, "the enterprise does not have sub-portfolios")

	// An empty map also writes the hierarchy, so the create fails at once and
	// not at each later refresh.
	empty := withSubPortfolios(t, map[string]subPortfolioModel{})
	empty.ID = types.StringUnknown()
	createResp := resource.CreateResponse{State: providertest.EmptyState(t, portfolioSchema(t))}
	r.Create(t.Context(), resource.CreateRequest{Plan: portfolioPlan(t, empty)}, &createResp)
	providertest.AssertDiagnosticsContain(t, createResp.Diagnostics, "the enterprise does not have sub-portfolios")
}

// The first write of sub_portfolios would replace the sub-portfolios that
// Terraform does not manage, so the plan refuses it.
func TestPortfolioPlanRefusesUnmanagedSubPortfolios(t *testing.T) {
	f, r := newFakePortfolios(t)
	f.portfolio = map[string]any{"id": thePortfolioID, "children": []any{map[string]any{"id": "id-p", "name": "Payments",
		"children": []any{map[string]any{"id": "id-c", "name": "Cards"}}}}}
	unmanaged := nullPortfolioModel()
	unmanaged.ID = types.StringValue(thePortfolioID)
	planned := withSubPortfolios(t, map[string]subPortfolioModel{"s": subEntry("", "", "S")})
	modifyPlan := func(state portfolioModel) diag.Diagnostics {
		resp := resource.ModifyPlanResponse{Plan: portfolioPlan(t, planned)}
		r.ModifyPlan(t.Context(), resource.ModifyPlanRequest{State: portfolioState(t, state), Plan: portfolioPlan(t, planned)}, &resp)
		return resp.Diagnostics
	}
	providertest.AssertDiagnosticsContain(t, modifyPlan(unmanaged), "it would delete these ones: Payments, Cards")

	if d := modifyPlan(withSubPortfolios(t, map[string]subPortfolioModel{"p": subEntry("id-p", "", "Payments")})); d.HasError() {
		t.Errorf("managed sub_portfolios: %v", d)
	}
	f.portfolio["children"] = []any{}
	if d := modifyPlan(unmanaged); d.HasError() {
		t.Errorf("no sub-portfolios: %v", d)
	}
}
