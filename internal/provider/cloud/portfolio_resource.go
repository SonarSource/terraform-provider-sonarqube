package cloud

import (
	"context"
	_ "embed" // for the go:embed of the schema description
	"errors"
	"net/http"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework-validators/resourcevalidator"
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
	_ resource.Resource                     = &portfolioResource{}
	_ resource.ResourceWithConfigure        = &portfolioResource{}
	_ resource.ResourceWithImportState      = &portfolioResource{}
	_ resource.ResourceWithConfigValidators = &portfolioResource{}
	_ resource.ResourceWithValidateConfig   = &portfolioResource{}
)

//go:embed portfolio_resource.md
var portfolioDescription string

type portfolioResource struct{ client *client.Client }

type portfolioModel struct {
	ID                types.String `tfsdk:"id"`
	EnterpriseID      types.String `tfsdk:"enterprise_id"`
	Name              types.String `tfsdk:"name"`
	Description       types.String `tfsdk:"description"`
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

const cannotReadPortfolio = "Cannot read the portfolio "

// NewPortfolioResource returns the sonarqube_cloud_portfolio resource.
func NewPortfolioResource() resource.Resource {
	return &portfolioResource{}
}

func (r *portfolioResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_cloud_portfolio"
}

func (r *portfolioResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	nonEmpty := []validator.String{stringvalidator.LengthAtLeast(1)}
	resp.Schema = schema.Schema{MarkdownDescription: strings.TrimSpace(portfolioDescription), Attributes: map[string]schema.Attribute{
		"id": schema.StringAttribute{Computed: true, MarkdownDescription: "UUID of the portfolio.",
			PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown()}},
		"enterprise_id": schema.StringAttribute{Required: true, Validators: nonEmpty,
			PlanModifiers:       []planmodifier.String{stringplanmodifier.RequiresReplace()},
			MarkdownDescription: "UUID of the enterprise, such as `data.sonarqube_cloud_enterprise.main.id`. A change replaces the portfolio."},
		"name": schema.StringAttribute{Required: true, Validators: []validator.String{stringvalidator.LengthBetween(1, 300)},
			MarkdownDescription: "Name of the portfolio. The name does not have to be unique."},
		"description": schema.StringAttribute{Optional: true, Computed: true, Default: stringdefault.StaticString(""),
			Validators:          []validator.String{stringvalidator.LengthAtMost(300)},
			MarkdownDescription: "Description of the portfolio. The default is an empty string."},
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
	}}
}

// selectionPaths are the attributes of the selection modes. A portfolio has
// at most one mode, and none is the mode "none".
var selectionPaths = []path.Expression{
	path.MatchRoot("projects"), path.MatchRoot("tags"), path.MatchRoot("organizations"), path.MatchRoot("regular_expression"),
}

func (r *portfolioResource) ConfigValidators(context.Context) []resource.ConfigValidator {
	return []resource.ConfigValidator{resourcevalidator.Conflicting(selectionPaths...)}
}

func (r *portfolioResource) ValidateConfig(ctx context.Context, req resource.ValidateConfigRequest, resp *resource.ValidateConfigResponse) {
	var config portfolioModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if !config.Branch.IsNull() && config.Tags.IsNull() && config.Organizations.IsNull() && config.RegularExpression.IsNull() {
		resp.Diagnostics.AddAttributeError(path.Root("branch"), "branch needs tags, organizations or regular_expression",
			"branch names the branch of the projects that tags, organizations or regular_expression select. "+
				"To select a branch of one project, set branch in the projects entry.")
	}
	if config.Projects.IsNull() || config.Projects.IsUnknown() {
		return
	}
	var projects []portfolioProjectModel
	resp.Diagnostics.Append(config.Projects.ElementsAs(ctx, &projects, false)...)
	seen := map[string]bool{}
	for _, project := range projects {
		if project.Key.IsUnknown() || project.Key.IsNull() {
			continue
		}
		key := project.Key.ValueString()
		if seen[key] {
			resp.Diagnostics.AddAttributeError(path.Root("projects"), "Project "+key+" is selected more than once",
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
	definition := r.definition(ctx, plan, &resp.Diagnostics)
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
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *portfolioResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state portfolioModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	id := state.ID.ValueString()
	portfolio, err := r.client.GetPortfolio(ctx, id)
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
	r.setFrom(ctx, &state, portfolio, projectBranches(ctx, state.Projects, &resp.Diagnostics), &resp.Diagnostics)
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
	definition := r.definition(ctx, plan, &resp.Diagnostics)
	if resp.Diagnostics.HasError() || !r.keepHiddenProjects(ctx, plan.ID.ValueString(), selectionOf(state), &definition, &resp.Diagnostics) {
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

// keepHiddenProjects adds to a projects selection the selected branches of
// the projects that the token user cannot browse. The state does not show
// them, so without this an update would remove them. When all the selected
// projects are hidden, the state has no selection, and an update that keeps
// no selection keeps them too.
func (r *portfolioResource) keepHiddenProjects(ctx context.Context, id, stateSelection string, definition *client.PortfolioDefinition,
	diagnostics *diag.Diagnostics) bool {
	onlyHidden := stateSelection == client.PortfolioSelectionNone && definition.Selection == client.PortfolioSelectionNone
	if definition.Selection != client.PortfolioSelectionProjects && !onlyHidden {
		return true
	}
	portfolio, err := r.client.GetPortfolio(ctx, id)
	if errors.Is(err, client.ErrNotFound) {
		return true // The update reports it.
	}
	if err != nil {
		diagnostics.AddError(cannotReadPortfolio+id, err.Error()+userTokenHint)
		return false
	}
	hidden, err := r.hiddenBranchIDs(ctx, portfolio)
	if err != nil {
		diagnostics.AddError("Cannot read the projects of the portfolio", err.Error())
		return false
	}
	if onlyHidden && (portfolio.Selection != client.PortfolioSelectionProjects || len(portfolio.Projects) == 0) {
		return true
	}
	if onlyHidden && len(hidden) < len(portfolio.Projects) {
		diagnostics.AddError("The selection of the portfolio "+id+" changed",
			"The portfolio selects projects that are not in the state. Run terraform plan again.")
		return false
	}
	definition.Selection = client.PortfolioSelectionProjects
	definition.BranchIDs = append(definition.BranchIDs, hidden...)
	return true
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

// ImportState takes the UUID of a root portfolio. The hierarchy API manages
// the children, so this resource refuses them.
func (r *portfolioResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	portfolio, err := r.client.GetPortfolio(ctx, req.ID)
	// The API answers 400 for an ID that is not a UUID, and 404 for an unknown
	// portfolio or one that the token user cannot read.
	if errors.Is(err, client.ErrNotFound) || client.IsStatus(err, http.StatusBadRequest) {
		resp.Diagnostics.AddError("Portfolio "+req.ID+" not found",
			"The import ID must be the UUID of a portfolio that the token user can read."+userTokenHint)
		return
	}
	if err != nil {
		resp.Diagnostics.AddError(cannotReadPortfolio+req.ID, err.Error()+userTokenHint)
		return
	}
	if portfolio.ParentPortfolioID != nil && *portfolio.ParentPortfolioID != "" {
		resp.Diagnostics.AddError("Portfolio "+req.ID+" is not a root portfolio",
			"This resource manages root portfolios only. Import the root portfolio "+portfolio.RootPortfolioID+" instead.")
		return
	}
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("id"), portfolio.ID)...)
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("enterprise_id"), portfolio.EnterpriseID)...)
}
