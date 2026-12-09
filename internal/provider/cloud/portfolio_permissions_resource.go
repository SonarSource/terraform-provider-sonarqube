package cloud

import (
	"cmp"
	"context"
	_ "embed" // for the go:embed of the schema description
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/hashicorp/terraform-plugin-framework-validators/resourcevalidator"
	"github.com/hashicorp/terraform-plugin-framework-validators/setvalidator"
	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/SonarSource/terraform-provider-sonarqube/internal/client"
	"github.com/SonarSource/terraform-provider-sonarqube/internal/provider/configure"
	"github.com/SonarSource/terraform-provider-sonarqube/internal/provider/eventual"
)

var (
	_ resource.Resource                     = &portfolioPermissionsResource{}
	_ resource.ResourceWithConfigure        = &portfolioPermissionsResource{}
	_ resource.ResourceWithImportState      = &portfolioPermissionsResource{}
	_ resource.ResourceWithConfigValidators = &portfolioPermissionsResource{}
)

//go:embed portfolio_permissions_resource.md
var portfolioPermissionsDescription string

const (
	cannotReadPortfolioRoles = "Cannot read the portfolio roles"
	subPortfolioRoles        = "A sub-portfolio gets its roles from its root portfolio."
)

var portfolioRoleValues = []string{client.PortfolioRoleAdmin, client.PortfolioRoleEdit, client.PortfolioRoleView}

// NewPortfolioPermissionsResource returns the sonarqube_cloud_portfolio_permissions resource.
func NewPortfolioPermissionsResource() resource.Resource {
	return &portfolioPermissionsResource{readRetries: permissionReadRetries}
}

type portfolioPermissionsResource struct {
	portfolioMapper
	// readRetries are the waits before Read reads again when it finds no
	// roles, because a role change shows some seconds later.
	readRetries []time.Duration
}

type portfolioPermissionsModel struct {
	ID          types.String `tfsdk:"id"`
	PortfolioID types.String `tfsdk:"portfolio_id"`
	GroupID     types.String `tfsdk:"group_id"`
	Login       types.String `tfsdk:"login"`
	Permissions types.Set    `tfsdk:"permissions"`
}

// principalName is the group UUID or the login, as the import ID has it.
func (m portfolioPermissionsModel) principalName() (kind, name string) {
	if m.GroupID.IsNull() {
		return "user", m.Login.ValueString()
	}
	return "group", m.GroupID.ValueString()
}

func (m portfolioPermissionsModel) importID() string {
	kind, name := m.principalName()
	return m.PortfolioID.ValueString() + "/" + kind + "/" + name
}

func (r *portfolioPermissionsResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_cloud_portfolio_permissions"
}

func (r *portfolioPermissionsResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	replace := []planmodifier.String{stringplanmodifier.RequiresReplace()}
	nonEmpty := []validator.String{stringvalidator.LengthAtLeast(1)}
	resp.Schema = schema.Schema{MarkdownDescription: strings.TrimSpace(portfolioPermissionsDescription), Attributes: map[string]schema.Attribute{
		"id": schema.StringAttribute{Computed: true, Description: "Resource identifier.",
			PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown()}},
		"portfolio_id": schema.StringAttribute{Required: true, Validators: nonEmpty, PlanModifiers: replace,
			MarkdownDescription: "UUID of the root portfolio, such as `sonarqube_cloud_portfolio.main.id`."},
		"group_id": schema.StringAttribute{Optional: true, Validators: nonEmpty, PlanModifiers: replace,
			MarkdownDescription: "UUID of a group of an organization of the enterprise, such as `sonarqube_group.main.id`. " +
				"Set this or `login`."},
		"login": schema.StringAttribute{Optional: true, Validators: nonEmpty, PlanModifiers: replace,
			MarkdownDescription: "Exact login of a user of the enterprise. Set this or `group_id`."},
		"permissions": schema.SetAttribute{Required: true, ElementType: types.StringType,
			MarkdownDescription: "Complete nonempty set of portfolio roles for this principal: `admin`, `edit` and `view`.",
			Validators: []validator.Set{setvalidator.SizeAtLeast(1),
				setvalidator.ValueStringsAre(stringvalidator.OneOf(portfolioRoleValues...))}},
	}}
}

func (r *portfolioPermissionsResource) ConfigValidators(context.Context) []resource.ConfigValidator {
	return []resource.ConfigValidator{resourcevalidator.ExactlyOneOf(path.MatchRoot("group_id"), path.MatchRoot("login"))}
}

func (r *portfolioPermissionsResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	c, diagnostics := configure.CloudClient(req.ProviderData, "The sonarqube_cloud_portfolio_permissions resource manages portfolio roles")
	resp.Diagnostics.Append(diagnostics...)
	r.client = c
}

func (r *portfolioPermissionsResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan portfolioPermissionsModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if !resp.Diagnostics.HasError() {
		r.apply(ctx, &plan, &resp.State, &resp.Diagnostics)
	}
}

func (r *portfolioPermissionsResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan portfolioPermissionsModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if !resp.Diagnostics.HasError() {
		r.apply(ctx, &plan, &resp.State, &resp.Diagnostics)
	}
}

// apply makes the roles of the principal equal to the plan. Create does the
// same, so it also removes the roles from the permission template that the
// plan does not have.
func (r *portfolioPermissionsResource) apply(ctx context.Context, plan *portfolioPermissionsModel, state *tfsdk.State,
	diagnostics *diag.Diagnostics) {
	var desired []string
	diagnostics.Append(plan.Permissions.ElementsAs(ctx, &desired, false)...)
	if diagnostics.HasError() || r.rootPortfolio(ctx, plan.PortfolioID.ValueString(), subPortfolioRoles, diagnostics) == nil {
		return
	}
	principal, current, err := r.roles(ctx, *plan, nil)
	if errors.Is(err, client.ErrNotFound) && !plan.Login.IsNull() {
		diagnostics.AddAttributeError(path.Root("login"), notFound("User "+plan.Login.ValueString()),
			"No user of the enterprise has this login. The login must match exactly.")
		return
	}
	if err != nil {
		diagnostics.AddError(cannotReadPortfolioRoles, err.Error()+userTokenHint)
		return
	}
	extra := slices.DeleteFunc(slices.Clone(current), func(role client.PortfolioRole) bool { return slices.Contains(desired, role.Name) })
	if !r.canRemoveAdmin(ctx, *plan, principal, extra, diagnostics) {
		return
	}
	adds, _ := permissionDiff(roleNames(current), desired)
	for i, role := range adds {
		if err := r.client.AddPortfolioRole(ctx, plan.PortfolioID.ValueString(), principal, role); err != nil {
			diagnostics.AddError("Cannot add the portfolio role "+role, err.Error()+userTokenHint+r.partialHint(*plan, i > 0))
			return
		}
	}
	if !r.remove(ctx, principal, extra, len(adds) > 0, *plan, diagnostics) {
		return
	}
	plan.ID = types.StringValue(plan.importID())
	diagnostics.Append(state.Set(ctx, plan)...)
}

// remove removes the grants, admin last, so that the principal keeps its
// authority until the last write. changed tells if an earlier write changed
// the roles.
func (r *portfolioPermissionsResource) remove(ctx context.Context, principal client.PortfolioPrincipal, grants []client.PortfolioRole,
	changed bool, model portfolioPermissionsModel, diagnostics *diag.Diagnostics) bool {
	slices.SortFunc(grants, func(a, b client.PortfolioRole) int {
		return cmp.Or(cmp.Compare(removeRank(a.Name), removeRank(b.Name)), strings.Compare(a.Name, b.Name))
	})
	for i, grant := range grants {
		err := r.client.RemovePortfolioRole(ctx, principal, grant.ID)
		if client.IsLastPortfolioAdmin(err) {
			diagnostics.AddError("Cannot remove the portfolio role admin", lastAdmin+"\n\n"+err.Error()+r.partialHint(model, changed || i > 0))
			return false
		}
		if err != nil {
			diagnostics.AddError("Cannot remove the portfolio role "+grant.Name, err.Error()+userTokenHint+r.partialHint(model, changed || i > 0))
			return false
		}
	}
	return true
}

// lastAdmin explains the refusal to remove admin from the last user that has
// it.
const lastAdmin = "SonarQube Cloud refuses to remove admin from a user when no other user has admin, directly or " +
	"through a group. Give admin to another user first."

// canRemoveAdmin refuses, before any write, a removal of admin that locks out
// the token user. Without admin, the token user cannot read or change the
// roles of the portfolio. SonarQube Cloud refuses the removal of the last
// admin itself, and remove does it last.
func (r *portfolioPermissionsResource) canRemoveAdmin(ctx context.Context, model portfolioPermissionsModel,
	principal client.PortfolioPrincipal, grants []client.PortfolioRole, diagnostics *diag.Diagnostics) bool {
	if !slices.ContainsFunc(grants, func(g client.PortfolioRole) bool { return g.Name == client.PortfolioRoleAdmin }) {
		return true
	}
	self, err := r.client.TokenUserLogin(ctx)
	if err != nil {
		diagnostics.AddError("Cannot read the token user", err.Error())
		return false
	}
	if !principal.Group {
		if self != model.Login.ValueString() {
			return true
		}
		diagnostics.AddAttributeError(path.Root("permissions"), "The token user cannot remove its own admin role",
			"Without admin, the token user cannot read or change the roles of the portfolio. Keep admin in "+
				"permissions, or manage this resource with the token of another administrator. To destroy a "+
				"configuration that manages the portfolio and the roles of the token user, first remove this resource "+
				"from the state with a removed block and destroy = false. The roles stay until the portfolio is deleted.")
		return false
	}
	// The token user can have admin through this group. Only a direct grant
	// makes sure that it keeps admin.
	portfolioID := model.PortfolioID.ValueString()
	selfID, err := r.client.FindPortfolioUserID(ctx, portfolioID, self)
	if err != nil {
		diagnostics.AddError(cannotReadPortfolioRoles, err.Error()+userTokenHint)
		return false
	}
	admins, err := r.client.PortfolioUserAdmins(ctx, portfolioID)
	if err != nil {
		diagnostics.AddError(cannotReadPortfolioRoles, err.Error()+userTokenHint)
		return false
	}
	if !slices.Contains(admins, selfID) {
		diagnostics.AddAttributeError(path.Root("permissions"), "The token user can lose admin",
			"The token user does not have a direct admin role on the portfolio, so it can have admin only through a "+
				"group. Without admin, it cannot read or change the roles of the portfolio. Give the token user a direct "+
				"admin role first, or manage this resource with the token of another administrator. No role was changed.")
		return false
	}
	return true
}

// partialHint tells how to recover after a failed write when an earlier
// write changed the roles.
func (r *portfolioPermissionsResource) partialHint(model portfolioPermissionsModel, changed bool) string {
	if !changed {
		return ""
	}
	return "\n\nAn earlier write changed the roles, so they are now different from the configuration and the state. " +
		"Apply again after you correct the cause. If Terraform does not have this resource in the state, import it with the ID " +
		model.importID() + "."
}

// roles finds the principal and reads its roles. When the list is empty, it
// reads again after each of waits, because a recent change shows later. A
// missing portfolio and an unknown login match client.ErrNotFound.
func (r *portfolioPermissionsResource) roles(ctx context.Context, model portfolioPermissionsModel,
	waits []time.Duration) (client.PortfolioPrincipal, []client.PortfolioRole, error) {
	principal := client.PortfolioPrincipal{Group: true, ID: model.GroupID.ValueString()}
	if model.GroupID.IsNull() {
		id, err := r.client.FindPortfolioUserID(ctx, model.PortfolioID.ValueString(), model.Login.ValueString())
		if err != nil {
			return principal, nil, err
		}
		principal = client.PortfolioPrincipal{ID: id}
	}
	current, err := eventual.ReadAgain(ctx, waits,
		func() ([]client.PortfolioRole, error) {
			return r.client.GetPortfolioRoles(ctx, model.PortfolioID.ValueString(), principal)
		},
		func(current []client.PortfolioRole, err error) bool { return len(current) > 0 || err != nil })
	return principal, current, err
}

// Read removes the resource from the state when the principal has no role,
// because then there is nothing that the resource manages.
func (r *portfolioPermissionsResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state portfolioPermissionsModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	portfolioID := state.PortfolioID.ValueString()
	_, current, err := r.roles(ctx, state, r.readRetries)
	kind, name := state.principalName()
	switch {
	case errors.Is(err, client.ErrNotFound):
		resp.Diagnostics.AddWarning("The portfolio "+portfolioID+" or the "+kind+" "+name+" was not found",
			"Terraform removes the roles from the state. The portfolio or the "+kind+" was deleted, or the token user "+
				"cannot read it any more.")
		resp.State.RemoveResource(ctx)
		return
	case err != nil:
		resp.Diagnostics.AddError(cannotReadPortfolioRoles, err.Error()+userTokenHint)
		return
	case len(current) == 0:
		resp.State.RemoveResource(ctx)
		return
	}
	permissions, d := types.SetValueFrom(ctx, types.StringType, roleNames(current))
	resp.Diagnostics.Append(d...)
	state.Permissions = permissions
	state.ID = types.StringValue(state.importID())
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

func (r *portfolioPermissionsResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state portfolioPermissionsModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	principal, current, err := r.roles(ctx, state, r.readRetries)
	if errors.Is(err, client.ErrNotFound) {
		return
	}
	if err != nil {
		resp.Diagnostics.AddError(cannotReadPortfolioRoles, err.Error()+userTokenHint)
		return
	}
	if r.canRemoveAdmin(ctx, state, principal, current, &resp.Diagnostics) {
		r.remove(ctx, principal, current, false, state, &resp.Diagnostics)
	}
}

// ImportState takes <portfolio_id>/group/<group_id> or
// <portfolio_id>/user/<login>, and refuses a sub-portfolio.
func (r *portfolioPermissionsResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	scope, kind, name, ok := parsePermissionImportID(req.ID, 1)
	if !ok {
		resp.Diagnostics.AddError("Invalid portfolio permission import ID",
			"Use <portfolio_id>/group/<group_id> or <portfolio_id>/user/<login>.")
		return
	}
	if r.rootPortfolio(ctx, scope[0], subPortfolioRoles, &resp.Diagnostics) == nil {
		return
	}
	attribute := "login"
	if kind == "group" {
		attribute = "group_id"
	}
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("portfolio_id"), scope[0])...)
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root(attribute), name)...)
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("id"), req.ID)...)
}

// removeRank puts admin last.
func removeRank(name string) int {
	if name == client.PortfolioRoleAdmin {
		return 1
	}
	return 0
}

func roleNames(roles []client.PortfolioRole) []string {
	names := make([]string, len(roles))
	for i, role := range roles {
		names[i] = role.Name
	}
	return names
}
