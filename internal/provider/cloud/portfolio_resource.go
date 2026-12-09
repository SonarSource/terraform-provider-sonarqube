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
	hasTree := len(plan.SubPortfolios.Elements()) > 0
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
	portfolio, err := r.client.GetPortfolioTree(ctx, id)
	if errors.Is(err, client.ErrNotFound) {
		resp.Diagnostics.AddWarning("The portfolio "+id+" was not found",
			"Terraform removes the portfolio from the state. The portfolio was deleted, or the token user cannot read it any more.")
		resp.State.RemoveResource(ctx)
		return
	}
	if err != nil {
		resp.Diagnostics.AddError("Cannot read the portfolio "+id, err.Error()+userTokenHint)
		return
	}
	r.setFrom(ctx, &state, portfolio, state, &resp.Diagnostics)
	if resp.Diagnostics.HasError() {
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

func (r *portfolioResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan portfolioModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	definition := r.definition(ctx, plan.EnterpriseID.ValueString(), plan.Name, plan.Description, plan.portfolioSelectionModel,
		path.Empty(), &resp.Diagnostics)
	if resp.Diagnostics.HasError() {
		return
	}
	// Without sub_portfolios, a PATCH keeps the sub-portfolios as they are.
	if !plan.SubPortfolios.IsNull() {
		request := r.subPortfolioRequest(ctx, plan, &resp.Diagnostics)
		if !resp.Diagnostics.HasError() && r.writeHierarchy(ctx, &plan, definition, request, &resp.Diagnostics) {
			resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
		}
		return
	}
	if _, err := r.client.UpdatePortfolio(ctx, plan.ID.ValueString(), definition); err != nil {
		detail := err.Error()
		if isAccessDenied(err) {
			detail += userTokenHint
		}
		resp.Diagnostics.AddError("Cannot update the portfolio "+plan.ID.ValueString(), detail)
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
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
	tree, err := r.client.GetPortfolioTree(ctx, portfolio.ID)
	if err != nil {
		resp.Diagnostics.AddError("Cannot read the sub-portfolios of the portfolio "+portfolio.ID, err.Error()+userTokenHint)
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
