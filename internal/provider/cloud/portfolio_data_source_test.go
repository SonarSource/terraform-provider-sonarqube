package cloud

import (
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/datasource/schema"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/SonarSource/terraform-provider-sonarqube/internal/provider/providertest"
)

func portfolioDataSourceSchema(t *testing.T) schema.Schema {
	t.Helper()
	var resp datasource.SchemaResponse
	NewPortfolioDataSource().Schema(t.Context(), datasource.SchemaRequest{}, &resp)
	return resp.Schema
}

// readPortfolioDataSource reads with the configuration of the attributes, and
// returns the state.
func readPortfolioDataSource(t *testing.T, r *portfolioResource, attributes map[string]string) datasource.ReadResponse {
	t.Helper()
	s := portfolioDataSourceSchema(t)
	d := &portfolioDataSource{portfolioMapper: r.portfolioMapper}
	resp := datasource.ReadResponse{State: tfsdk.State{Schema: s, Raw: providertest.EmptyState(t, portfolioSchema(t)).Raw}}
	// The data source has the attributes of the resource, so the value of the
	// resource schema has the type of the data source schema.
	config := tfsdk.Config{Schema: s, Raw: providertest.SchemaValue(t, portfolioSchema(t), attributes)}
	d.Read(t.Context(), datasource.ReadRequest{Config: config}, &resp)
	return resp
}

func TestPortfolioDataSourceByName(t *testing.T) {
	// Only the exact name matches. Then the data source reads the tree.
	twoMatches := fmt.Sprintf(`{"portfolios":[{"id":%q,"name":"Backend"},{"id":"other","name":"Backend 2"}],"page":{"total":2}}`, thePortfolioID)
	for _, tc := range []struct {
		name, list, want string
	}{
		{"one exact match", twoMatches, ""},
		{"no match", `{"portfolios":[{"id":"other","name":"Backend 2"}],"page":{"total":1}}`, "Portfolio Backend not found"},
		{"two matches", `{"portfolios":[{"id":"a","name":"Backend"},{"id":"b","name":"Backend"}],"page":{"total":2}}`,
			"These root portfolios of the enterprise have this name: a, b"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f, r := newFakePortfolios(t)
			f.list = tc.list
			f.portfolio = map[string]any{"id": thePortfolioID, "enterpriseId": "e", "name": "Backend", "selection": "regex", "regularExpression": "^a",
				"children": []any{map[string]any{"id": "child", "name": "API", "selection": "none"}}}
			resp := readPortfolioDataSource(t, r, map[string]string{"enterprise_id": "e", "name": "Backend"})
			if tc.want != "" {
				providertest.AssertDiagnosticsContain(t, resp.Diagnostics, tc.want)
				return
			}
			got := providertest.ReadModel[portfolioModel](t, resp.State)
			if resp.Diagnostics.HasError() || got.ID.ValueString() != thePortfolioID || got.RegularExpression.ValueString() != "^a" ||
				!strings.Contains(got.SubPortfolios.String(), `"child":{`) {
				t.Errorf("state = %+v, diagnostics = %v", got, resp.Diagnostics)
			}
		})
	}
}

func TestPortfolioDataSourceByID(t *testing.T) {
	f, r := newFakePortfolios(t)
	f.portfolio = map[string]any{"id": thePortfolioID, "enterpriseId": "e", "name": "Backend", "selection": "none",
		"rootPortfolioId": "root-id", "parentPortfolioId": "parent-id"}
	resp := readPortfolioDataSource(t, r, map[string]string{"id": thePortfolioID})
	providertest.AssertDiagnosticsContain(t, resp.Diagnostics, "Use the root portfolio root-id instead")

	f.portfolio["parentPortfolioId"] = nil
	resp = readPortfolioDataSource(t, r, map[string]string{"id": thePortfolioID})
	if got := providertest.ReadModel[portfolioModel](t, resp.State); resp.Diagnostics.HasError() || got.EnterpriseID != types.StringValue("e") {
		t.Errorf("state = %+v, diagnostics = %v", got, resp.Diagnostics)
	}
}

// A project that the token user cannot browse is not in projects, and the
// read warns that the list is not complete.
func TestPortfolioDataSourceWarnsOfHiddenProjects(t *testing.T) {
	f, r := newFakePortfolios(t)
	f.portfolio = map[string]any{"id": thePortfolioID, "enterpriseId": "e", "name": "Backend", "selection": "projects",
		"projects": []map[string]string{{"id": projectAID, "branchId": projectAID}, {"id": hiddenProjectID, "branchId": "hidden-branch"}}}
	resp := readPortfolioDataSource(t, r, map[string]string{"id": thePortfolioID})
	warnings := resp.Diagnostics.Warnings()
	if resp.Diagnostics.HasError() || len(warnings) != 1 || !strings.Contains(warnings[0].Summary(), "selects 1 projects that the token user cannot browse") {
		t.Fatalf("diagnostics = %v, want the warning about a hidden project", resp.Diagnostics)
	}
	if got := providertest.ReadModel[portfolioModel](t, resp.State); got.ID.ValueString() != thePortfolioID || len(got.Projects.Elements()) != 1 {
		t.Errorf("state = %+v, want the portfolio with project-a only", got)
	}
}

func TestPortfolioDataSourceListFailure(t *testing.T) {
	r := newFailingPortfolios(t, http.StatusForbidden)
	resp := readPortfolioDataSource(t, r, map[string]string{"enterprise_id": "e", "name": "Backend"})
	providertest.AssertDiagnosticsContain(t, resp.Diagnostics, "Cannot list the portfolios of the enterprise e")
}
