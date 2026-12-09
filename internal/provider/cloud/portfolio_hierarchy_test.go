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
	providertest.AssertDiagnosticsContain(t, resp.Diagnostics, "Cannot write the sub-portfolios of the portfolio "+thePortfolioID)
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
