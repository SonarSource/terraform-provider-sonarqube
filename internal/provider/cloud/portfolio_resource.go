package cloud

import (
	"context"
	_ "embed" // for the go:embed of the schema description
	"errors"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework-validators/setvalidator"
	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringdefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/SonarSource/terraform-provider-sonarqube/internal/client"
	"github.com/SonarSource/terraform-provider-sonarqube/internal/provider/configure"
	"github.com/SonarSource/terraform-provider-sonarqube/internal/provider/validate"
)

var (
	_ resource.Resource                   = &portfolioResource{}
	_ resource.ResourceWithConfigure      = &portfolioResource{}
	_ resource.ResourceWithImportState    = &portfolioResource{}
	_ resource.ResourceWithValidateConfig = &portfolioResource{}
	_ resource.ResourceWithModifyPlan     = &portfolioResource{}
)

//go:embed portfolio_resource.md
var portfolioDescription string

type portfolioResource struct{ portfolioMapper }

type portfolioModel struct {
	ID           types.String `tfsdk:"id"`
	EnterpriseID types.String `tfsdk:"enterprise_id"`
	Name         types.String `tfsdk:"name"`
	Description  types.String `tfsdk:"description"`
	portfolioSelectionModel
	SubPortfolios types.Map `tfsdk:"sub_portfolios"`
}

// portfolioSelectionModel has the selection attributes, which a root
// portfolio and a sub-portfolio share. At most one mode attribute is set.
type portfolioSelectionModel struct {
	Projects          types.Set    `tfsdk:"projects"`
	Tags              types.Set    `tfsdk:"tags"`
	Organizations     types.Set    `tfsdk:"organizations"`
	RegularExpression types.String `tfsdk:"regular_expression"`
	Branch            types.String `tfsdk:"branch"`
}

type portfolioProjectModel struct {
	Key    types.String `tfsdk:"key"`
	Branch types.String `tfsdk:"branch"`
}

var portfolioProjectType = types.ObjectType{AttrTypes: map[string]attr.Type{
	"key":    types.StringType,
	"branch": types.StringType,
}}

const (
	cannotReadPortfolio     = "Cannot read the portfolio "
	cannotReadSubPortfolios = "Cannot read the sub-portfolios of the portfolio "
)

// NewPortfolioResource returns the sonarqube_cloud_portfolio resource.
func NewPortfolioResource() resource.Resource {
	return &portfolioResource{}
}

func (r *portfolioResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_cloud_portfolio"
}

func (r *portfolioResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	attributes := portfolioSelectionAttributes()
	attributes["id"] = schema.StringAttribute{Computed: true, MarkdownDescription: "UUID of the portfolio.",
		PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown()}}
	attributes["enterprise_id"] = schema.StringAttribute{Required: true, Validators: []validator.String{stringvalidator.LengthAtLeast(1)},
		PlanModifiers:       []planmodifier.String{stringplanmodifier.RequiresReplace()},
		MarkdownDescription: "UUID of the enterprise, such as `data.sonarqube_cloud_enterprise.main.id`. A change replaces the portfolio."}
	attributes["name"], attributes["description"] = portfolioNameAttributes()
	attributes["sub_portfolios"] = subPortfoliosAttribute()
	resp.Schema = schema.Schema{MarkdownDescription: strings.TrimSpace(portfolioDescription), Attributes: attributes}
}

// portfolioNameAttributes are the name and the description of a portfolio
// or a sub-portfolio.
func portfolioNameAttributes() (name, description schema.StringAttribute) {
	return schema.StringAttribute{Required: true, Validators: []validator.String{stringvalidator.LengthBetween(1, 300)},
			MarkdownDescription: "Name of the portfolio. The name does not have to be unique."},
		schema.StringAttribute{Optional: true, Computed: true, Default: stringdefault.StaticString(""),
			Validators:          []validator.String{stringvalidator.LengthAtMost(300)},
			MarkdownDescription: "Description of the portfolio. The default is an empty string."}
}

// portfolioSelectionAttributes are the attributes of portfolioSelectionModel.
func portfolioSelectionAttributes() map[string]schema.Attribute {
	nonEmpty := []validator.String{stringvalidator.LengthAtLeast(1)}
	return map[string]schema.Attribute{
		"projects": schema.SetNestedAttribute{Optional: true, Validators: []validator.Set{setvalidator.SizeAtLeast(1)},
			MarkdownDescription: "The project branches that the portfolio selects, one branch for each project. " +
				"Only long-lived branches are permitted.",
			NestedObject: schema.NestedAttributeObject{Attributes: map[string]schema.Attribute{
				"key": schema.StringAttribute{Required: true, Validators: validate.ProjectKey(),
					MarkdownDescription: "Key of the project. The project must be in an organization of the enterprise."},
				"branch": schema.StringAttribute{Optional: true, Validators: nonEmpty,
					MarkdownDescription: "Name of a long-lived branch of the project. When it is not set, the portfolio " +
						"selects the main branch."},
			}}},
		"tags": schema.SetAttribute{Optional: true, ElementType: types.StringType,
			Validators:          []validator.Set{setvalidator.SizeAtLeast(1), setvalidator.ValueStringsAre(nonEmpty...)},
			MarkdownDescription: "The portfolio selects the projects of the enterprise that have one of these project tags."},
		"organizations": schema.SetAttribute{Optional: true, ElementType: types.StringType,
			Validators: []validator.Set{setvalidator.SizeAtLeast(1),
				setvalidator.ValueStringsAre(validate.OrganizationKey()...)},
			MarkdownDescription: "Keys of organizations of the enterprise. The portfolio selects all their projects."},
		"regular_expression": schema.StringAttribute{Optional: true, Validators: validate.Trimmed(),
			MarkdownDescription: "The portfolio selects the projects of the enterprise whose key matches this regular expression."},
		"branch": schema.StringAttribute{Optional: true, Validators: validate.Trimmed(),
			MarkdownDescription: "With `tags`, `organizations` or `regular_expression`, the name of the branch to " +
				"select in each project. A project without this branch is left out. When it is not set, the portfolio " +
				"selects the main branches."},
	}
}

func (r *portfolioResource) ValidateConfig(ctx context.Context, req resource.ValidateConfigRequest, resp *resource.ValidateConfigResponse) {
	var config portfolioModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	if resp.Diagnostics.HasError() {
		return
	}
	validateSelection(ctx, config.portfolioSelectionModel, path.Empty(), &resp.Diagnostics)
	validateSubPortfolios(ctx, config.SubPortfolios, &resp.Diagnostics)
}

// validateSelection checks the selection attributes of the portfolio or the
// sub-portfolio at the path.
func validateSelection(ctx context.Context, s portfolioSelectionModel, at path.Path, diagnostics *diag.Diagnostics) {
	// An unknown value can be null at apply time, so only known values count.
	modes := 0
	for _, value := range []attr.Value{s.Projects, s.Tags, s.Organizations, s.RegularExpression} {
		if !value.IsNull() && !value.IsUnknown() {
			modes++
		}
	}
	if modes > 1 {
		diagnostics.AddAttributeError(at, "More than one selection mode",
			"Set only one of projects, tags, organizations and regular_expression. Set none of them to select no projects.")
	}
	if !s.Branch.IsNull() && s.Tags.IsNull() && s.Organizations.IsNull() && s.RegularExpression.IsNull() {
		diagnostics.AddAttributeError(at.AtName("branch"), "branch needs tags, organizations or regular_expression",
			"branch names the branch of the projects that tags, organizations or regular_expression select. "+
				"To select a branch of one project, set branch in the projects entry.")
	}
	if s.Projects.IsNull() || s.Projects.IsUnknown() {
		return
	}
	var projects []portfolioProjectModel
	diagnostics.Append(s.Projects.ElementsAs(ctx, &projects, false)...)
	seen := map[string]bool{}
	for _, project := range projects {
		if project.Key.IsUnknown() || project.Key.IsNull() {
			continue
		}
		key := project.Key.ValueString()
		if seen[key] {
			diagnostics.AddAttributeError(at.AtName("projects"), "Project "+key+" is selected more than once",
				"A portfolio can select one branch of each project.")
		}
		seen[key] = true
	}
}

func (r *portfolioResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	c, diagnostics := configure.CloudClient(req.ProviderData, "The sonarqube_cloud_portfolio resource manages a portfolio of an enterprise")
	resp.Diagnostics.Append(diagnostics...)
	r.client = c
}

func (r *portfolioResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan portfolioModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	enterpriseID := plan.EnterpriseID.ValueString()
	_, err := r.client.GetEnterprise(ctx, enterpriseID)
	if errors.Is(err, client.ErrNotFound) {
		resp.Diagnostics.AddAttributeError(path.Root("enterprise_id"), enterpriseNotFound(enterpriseID),
			"No enterprise with this ID was found. Check the ID, and check that the token user can read the enterprise."+userTokenHint)
		return
	}
	if err != nil {
		addEnterpriseReadError(&resp.Diagnostics, enterpriseID, err)
		return
	}
	definition := r.definition(ctx, enterpriseID, plan.Name, plan.Description, plan.portfolioSelectionModel, path.Empty(), &resp.Diagnostics)
	// An empty map writes the hierarchy too, so the create fails when the
	// enterprise does not have sub-portfolios.
	hasTree := !plan.SubPortfolios.IsNull()
	var request subPortfolioRequest
	if hasTree {
		request = r.subPortfolioRequest(ctx, plan, &resp.Diagnostics)
	}
	if resp.Diagnostics.HasError() {
		return
	}
	portfolio, err := r.client.CreatePortfolio(ctx, enterpriseID, definition)
	if err == nil && portfolio.ID == "" {
		err = errors.New("the API returned no portfolio ID")
	}
	if err != nil {
		detail := err.Error()
		if !refusedByServer(err) {
			detail += "\n\nThe portfolio was possibly created. Look for it in the enterprise, and import it or delete it."
		} else if isAccessDenied(err) {
			detail += userTokenHint
		}
		resp.Diagnostics.AddError("Cannot create the portfolio "+plan.Name.ValueString(), detail)
		return
	}
	plan.ID = types.StringValue(portfolio.ID)
	if hasTree && !r.writeHierarchy(ctx, &plan, definition, request, &resp.Diagnostics) {
		// Terraform keeps the new root portfolio as tainted, and replaces it.
		plan.SubPortfolios = types.MapValueMust(subPortfolioType, map[string]attr.Value{})
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *portfolioResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state portfolioModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	id := state.ID.ValueString()
	var portfolio *client.Portfolio
	var err error
	if state.SubPortfolios.IsNull() {
		portfolio, err = r.client.GetPortfolio(ctx, id)
	} else {
		portfolio, err = r.readTree(ctx, id)
	}
	if errors.Is(err, errNoHierarchy) {
		resp.Diagnostics.AddError(cannotReadSubPortfolios+id, err.Error()+" To keep the portfolio "+
			"without sub_portfolios, remove it from the state and import it again.")
		return
	}
	if errors.Is(err, client.ErrNotFound) {
		resp.Diagnostics.AddWarning("The portfolio "+id+" was not found",
			"Terraform removes the portfolio from the state. The portfolio was deleted, or the token user cannot read it any more.")
		resp.State.RemoveResource(ctx)
		return
	}
	if err != nil {
		resp.Diagnostics.AddError(cannotReadPortfolio+id, err.Error()+userTokenHint)
		return
	}
	r.setFrom(ctx, &state, portfolio, state, &resp.Diagnostics)
	if resp.Diagnostics.HasError() {
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

func (r *portfolioResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan, state portfolioModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	definition := r.definition(ctx, plan.EnterpriseID.ValueString(), plan.Name, plan.Description, plan.portfolioSelectionModel,
		path.Empty(), &resp.Diagnostics)
	if resp.Diagnostics.HasError() {
		return
	}
	id := plan.ID.ValueString()
	stateSelection := selectionOf(state.portfolioSelectionModel)
	// Without sub_portfolios, a PATCH keeps the sub-portfolios as they are.
	if !plan.SubPortfolios.IsNull() {
		tree, err := r.readTree(ctx, id)
		if err != nil {
			resp.Diagnostics.AddError(cannotReadSubPortfolios+id, err.Error()+userTokenHint)
			return
		}
		definition.Draft = tree.IsDraft
		stateChildren := r.stateSelections(ctx, state.SubPortfolios, &resp.Diagnostics)
		request := r.subPortfolioRequest(ctx, plan, &resp.Diagnostics)
		if !resp.Diagnostics.HasError() && treeMatchesState(id, tree.Children, stateChildren, &resp.Diagnostics) &&
			r.keepHiddenProjects(ctx, tree, stateSelection, &definition, &resp.Diagnostics) &&
			r.keepHiddenInTree(ctx, tree.Children, stateChildren, request.children, &resp.Diagnostics) &&
			r.writeHierarchy(ctx, &plan, definition, request, &resp.Diagnostics) {
			resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
		}
		return
	}
	if definition.Selection == client.PortfolioSelectionProjects || stateSelection == client.PortfolioSelectionNone {
		current, err := r.client.GetPortfolio(ctx, id)
		switch {
		case errors.Is(err, client.ErrNotFound):
			// The update reports it.
		case err != nil:
			resp.Diagnostics.AddError(cannotReadPortfolio+id, err.Error()+userTokenHint)
			return
		case !r.keepHiddenProjects(ctx, current, stateSelection, &definition, &resp.Diagnostics):
			return
		}
	}
	if _, err := r.client.UpdatePortfolio(ctx, id, definition); err != nil {
		detail := err.Error()
		if isAccessDenied(err) {
			detail += userTokenHint
		}
		resp.Diagnostics.AddError("Cannot update the portfolio "+id, detail)
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

// keepHiddenProjects adds to a projects selection the selected branches of
// the projects that the token user cannot browse. The state does not show
// them, so without this an update would remove them. When all the selected
// projects are hidden, the state has no selection, and an update that keeps
// no selection keeps them too.
func (r *portfolioResource) keepHiddenProjects(ctx context.Context, current *client.Portfolio, stateSelection string,
	definition *client.PortfolioDefinition, diagnostics *diag.Diagnostics) bool {
	onlyHidden := stateSelection == client.PortfolioSelectionNone && definition.Selection == client.PortfolioSelectionNone
	if definition.Selection != client.PortfolioSelectionProjects && !onlyHidden {
		return true
	}
	hidden, err := r.hiddenBranchIDs(ctx, current)
	if err != nil {
		diagnostics.AddError("Cannot read the projects of the portfolio", err.Error())
		return false
	}
	if onlyHidden && (current.Selection != client.PortfolioSelectionProjects || len(current.Projects) == 0) {
		return true
	}
	if onlyHidden && len(hidden) < len(current.Projects) {
		diagnostics.AddError("The selection of the portfolio "+current.ID+" changed",
			"The portfolio selects projects that are not in the state. Run terraform plan again.")
		return false
	}
	definition.Selection = client.PortfolioSelectionProjects
	definition.BranchIDs = append(definition.BranchIDs, hidden...)
	return true
}

// stateSelections maps the ID of each sub-portfolio in the state to its
// selection mode.
func (r *portfolioResource) stateSelections(ctx context.Context, value types.Map, diagnostics *diag.Diagnostics) map[string]string {
	var entries map[string]subPortfolioModel
	diagnostics.Append(value.ElementsAs(ctx, &entries, false)...)
	selections := map[string]string{}
	for _, entry := range entries {
		if entry.ID.ValueString() != "" {
			selections[entry.ID.ValueString()] = selectionOf(entry.portfolioSelectionModel)
		}
	}
	return selections
}

// treeMatchesState refuses a sub-portfolio that is not in the state: it was
// made after the plan, and the hierarchy write would delete it.
func treeMatchesState(id string, tree []client.Portfolio, state map[string]string, diagnostics *diag.Diagnostics) bool {
	var added []string
	walkTree(tree, func(p *client.Portfolio) {
		if _, ok := state[p.ID]; !ok {
			added = append(added, p.Name)
		}
	})
	if len(added) > 0 {
		diagnostics.AddError("The sub-portfolios of the portfolio "+id+" changed",
			"These sub-portfolios are not in the state, and the update would delete them: "+strings.Join(added, ", ")+
				". Run terraform plan again.")
		return false
	}
	return true
}

// keepHiddenInTree keeps the hidden projects of each sub-portfolio of the
// request that exists.
func (r *portfolioResource) keepHiddenInTree(ctx context.Context, current []client.Portfolio, stateSelections map[string]string,
	children []client.SubPortfolio, diagnostics *diag.Diagnostics) bool {
	byID := map[string]*client.Portfolio{}
	walkTree(current, func(p *client.Portfolio) { byID[p.ID] = p })
	var walk func([]client.SubPortfolio) bool
	walk = func(nodes []client.SubPortfolio) bool {
		for i := range nodes {
			existing, ok := byID[nodes[i].ID]
			if ok && !r.keepHiddenProjects(ctx, existing, stateSelections[nodes[i].ID], &nodes[i].Definition, diagnostics) {
				return false
			}
			if !walk(nodes[i].Children) {
				return false
			}
		}
		return true
	}
	return walk(children)
}

// ModifyPlan refuses the first write of sub_portfolios when the portfolio has
// sub-portfolios: the write replaces all of them, and the plan does not show
// the ones that it deletes.
func (r *portfolioResource) ModifyPlan(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {
	if req.State.Raw.IsNull() || req.Plan.Raw.IsNull() {
		return
	}
	var id types.String
	var state, plan types.Map
	resp.Diagnostics.Append(req.State.GetAttribute(ctx, path.Root("id"), &id)...)
	resp.Diagnostics.Append(req.State.GetAttribute(ctx, path.Root("sub_portfolios"), &state)...)
	resp.Diagnostics.Append(req.Plan.GetAttribute(ctx, path.Root("sub_portfolios"), &plan)...)
	if resp.Diagnostics.HasError() || !state.IsNull() || plan.IsNull() {
		return
	}
	tree, err := r.readTree(ctx, id.ValueString())
	switch {
	case errors.Is(err, errNoHierarchy):
		resp.Diagnostics.AddAttributeError(path.Root("sub_portfolios"), "Sub-portfolios are not available", err.Error())
	case err != nil:
		resp.Diagnostics.AddError(cannotReadSubPortfolios+id.ValueString(), err.Error()+userTokenHint)
	case len(tree.Children) > 0:
		resp.Diagnostics.AddAttributeError(path.Root("sub_portfolios"), "The portfolio has sub-portfolios that Terraform does not manage",
			"A write of sub_portfolios replaces all the sub-portfolios, so it would delete these ones: "+portfolioNames(tree.Children)+
				". To manage them, remove the portfolio from the state and import it again. The import reads the "+
				"sub-portfolios, keyed by their ID. Or delete them first.")
	}
}

func (r *portfolioResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state portfolioModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if err := r.client.DeletePortfolio(ctx, state.ID.ValueString()); err != nil {
		resp.Diagnostics.AddError("Cannot delete the portfolio "+state.ID.ValueString(), err.Error()+userTokenHint)
	}
}

// ImportState takes the UUID of a root portfolio, and refuses a
// sub-portfolio. When the root has sub-portfolios, an empty sub_portfolios
// map makes Read fill it, keyed by sub-portfolio ID.
func (r *portfolioResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	portfolio := r.rootPortfolio(ctx, req.ID, onlyRootPortfolios, &resp.Diagnostics)
	if portfolio == nil {
		return
	}
	tree, err := r.readTree(ctx, portfolio.ID)
	if err != nil && !errors.Is(err, errNoHierarchy) {
		resp.Diagnostics.AddError(cannotReadSubPortfolios+portfolio.ID, err.Error()+userTokenHint)
		return
	}
	subPortfolios := types.MapNull(subPortfolioType)
	if len(tree.Children) > 0 {
		subPortfolios = types.MapValueMust(subPortfolioType, map[string]attr.Value{})
	}
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("sub_portfolios"), subPortfolios)...)
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("id"), portfolio.ID)...)
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("enterprise_id"), portfolio.EnterpriseID)...)
}
