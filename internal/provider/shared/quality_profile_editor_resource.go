package shared

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework-validators/resourcevalidator"
	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/SonarSource/terraform-provider-sonarqube/internal/client"
	"github.com/SonarSource/terraform-provider-sonarqube/internal/provider/configure"
	"github.com/SonarSource/terraform-provider-sonarqube/internal/provider/validate"
)

var (
	_ resource.Resource                     = &qualityProfileEditorResource{}
	_ resource.ResourceWithConfigure        = &qualityProfileEditorResource{}
	_ resource.ResourceWithImportState      = &qualityProfileEditorResource{}
	_ resource.ResourceWithConfigValidators = &qualityProfileEditorResource{}
)

// NewQualityProfileEditorResource returns the sonarqube_quality_profile_editor
// resource.
func NewQualityProfileEditorResource() resource.Resource { return &qualityProfileEditorResource{} }

type qualityProfileEditorResource struct{ client *client.Client }

type qualityProfileEditorResourceModel struct {
	ID                types.String `tfsdk:"id"`
	Organization      types.String `tfsdk:"organization"`
	QualityProfileKey types.String `tfsdk:"quality_profile_key"`
	GroupName         types.String `tfsdk:"group_name"`
	Login             types.String `tfsdk:"login"`
}

func (m qualityProfileEditorResourceModel) editor() client.PermissionPrincipal {
	if !m.GroupName.IsNull() {
		return client.PermissionPrincipal{Group: true, Name: m.GroupName.ValueString()}
	}
	return client.PermissionPrincipal{Name: m.Login.ValueString()}
}

// editorName names the editor in diagnostics.
func (m qualityProfileEditorResourceModel) editorName() string {
	editor := m.editor()
	return "the " + editor.Kind() + " " + editor.Name
}

func (m qualityProfileEditorResourceModel) importID() string {
	editor := m.editor()
	return m.Organization.ValueString() + "/" + m.QualityProfileKey.ValueString() + "/" + editor.Kind() + "/" + editor.Name
}

func (r *qualityProfileEditorResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_quality_profile_editor"
}

func (r *qualityProfileEditorResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	replace := []planmodifier.String{stringplanmodifier.RequiresReplace()}
	resp.Schema = schema.Schema{
		MarkdownDescription: "This resource lets one group or one user edit one custom quality profile. The editor can " +
			"then change the rules, the projects, the name and the parent of the profile, and let other groups and " +
			"users edit it too. The editor does not need the Administer Quality Profiles permission. Destroy takes " +
			"the right from the editor. A change to any attribute replaces the resource.\n\n" +
			"A rename of the profile does not change the resource. When someone takes the right from the editor " +
			"outside of Terraform, or deletes the profile, the next plan shows that the resource must be created " +
			"again.\n\n" +
			"## Requirements\n\n" +
			"Built-in profiles cannot have editors. A user must be a member of the organization. The token needs " +
			"the Administer Quality Profiles permission, or the right to edit the profile.\n\n" +
			"SonarQube Cloud permits editors only on the Enterprise plan. The Team plan " +
			"does not permit them. On a plan that does not permit editors, a refresh does not find the editor, " +
			"and the next apply fails. However, the server keeps the stored right. Destroy the editors before the " +
			"organization moves to such a plan. After the move, a destroy with `-refresh=false` only removes the " +
			"resource from the state, with a warning.\n\n" +
			"This resource uses web services that SonarQube Cloud marks as internal.\n\n" +
			"## Import\n\n" +
			"Import a group with `<organization>/<quality_profile_key>/group/<group_name>`, and a user with " +
			"`<organization>/<quality_profile_key>/user/<login>`. The group name can contain `/`.",
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{Computed: true, Description: "The import ID.",
				PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown()}},
			"organization": schema.StringAttribute{Required: true, PlanModifiers: replace,
				Description: "Key of the organization that owns the profile.", Validators: validate.OrganizationKey()},
			"quality_profile_key": schema.StringAttribute{Required: true, PlanModifiers: replace,
				Description: "Key of a custom quality profile, for example the `key` of a `sonarqube_quality_profile`.",
				Validators: []validator.String{stringvalidator.LengthAtLeast(1), stringvalidator.RegexMatches(
					regexp.MustCompile(`^[^/]+$`), "must not contain /")}},
			"group_name": schema.StringAttribute{Optional: true, PlanModifiers: replace,
				Description: "Name of the group. Use the same case as the group, so that the configuration and SonarQube " +
					"Cloud show the same name. Set exactly one of `group_name` and `login`.",
				Validators: []validator.String{stringvalidator.LengthBetween(1, 255)}},
			"login": schema.StringAttribute{Optional: true, PlanModifiers: replace,
				Description: "Login of the user, with the same case. Set exactly one of `group_name` and `login`.",
				Validators:  []validator.String{stringvalidator.LengthAtLeast(1)}},
		},
	}
}

func (r *qualityProfileEditorResource) ConfigValidators(context.Context) []resource.ConfigValidator {
	return []resource.ConfigValidator{resourcevalidator.ExactlyOneOf(path.MatchRoot("group_name"), path.MatchRoot("login"))}
}

func (r *qualityProfileEditorResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	c, diagnostics := configure.CloudClient(req.ProviderData, "The sonarqube_quality_profile_editor resource manages an editor")
	resp.Diagnostics.Append(diagnostics...)
	r.client = c
}

// errBuiltInProfile reports a built-in profile, which cannot have editors.
var errBuiltInProfile = errors.New("the profile is built-in, and a built-in profile cannot have editors. Use a custom profile")

// withProfile reads the name and the language of the profile from its key,
// and runs call with them. The editor web services name the profile, so a
// rename between the lookup and the call gives a 404. Then withProfile reads
// the profile again and runs call once more. A missing profile from the
// lookup matches client.ErrNotFound. A 404 of the second call does not, so
// that a caller does not take it for a deleted profile. A call can also wrap
// client.ErrNotFound on purpose, for example when it cannot tell that the
// identity it just used is still the one of the profile with the key: that
// asks withProfile for the same retry, with a freshly read name.
func (r *qualityProfileEditorResource) withProfile(ctx context.Context, m qualityProfileEditorResourceModel,
	call func(client.QualityProfile) error) error {
	for attempt := 1; ; attempt++ {
		profile, err := r.client.GetQualityProfile(ctx, m.Organization.ValueString(), "", m.QualityProfileKey.ValueString())
		if err != nil {
			return err
		}
		err = call(*profile)
		if !errors.Is(err, client.ErrNotFound) {
			return err
		}
		if attempt == 2 {
			return fmt.Errorf("the profile changed its name during the call: %s", err.Error())
		}
	}
}

func (r *qualityProfileEditorResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan qualityProfileEditorResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	organization, key := plan.Organization.ValueString(), plan.QualityProfileKey.ValueString()
	err := r.withProfile(ctx, plan, func(profile client.QualityProfile) error {
		if profile.IsBuiltIn {
			return errBuiltInProfile
		}
		return r.client.AddQualityProfileEditor(ctx, organization, profile, plan.editor())
	})
	summary := "Cannot let " + plan.editorName() + " edit the quality profile " + key
	switch {
	case errors.Is(err, client.ErrNotFound):
		resp.Diagnostics.AddAttributeError(path.Root("quality_profile_key"), summary,
			"No quality profile with this key is in the organization "+organization+". Check the key.")
	case errors.Is(err, errBuiltInProfile):
		resp.Diagnostics.AddAttributeError(path.Root("quality_profile_key"), summary, err.Error()+".")
	case err != nil:
		resp.Diagnostics.AddError(summary, organizationErrorDetail(err, organization))
	default:
		plan.ID = types.StringValue(plan.importID())
		resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
	}
}

func (r *qualityProfileEditorResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state qualityProfileEditorResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	organization := state.Organization.ValueString()
	found := false
	err := r.withProfile(ctx, state, func(profile client.QualityProfile) (err error) {
		found, err = r.client.HasQualityProfileEditor(ctx, organization, profile, state.editor())
		return err
	})
	switch {
	case errors.Is(err, client.ErrOrganizationNotFound):
		resp.Diagnostics.AddWarning(organizationNotFound(organization),
			"Terraform removes the quality profile editor from the state. The organization was deleted, or "+
				"the token cannot read it any more.")
		resp.State.RemoveResource(ctx)
	case errors.Is(err, client.ErrNotFound), err == nil && !found:
		resp.State.RemoveResource(ctx)
	case err != nil:
		resp.Diagnostics.AddError("Cannot read the editors of the quality profile "+state.QualityProfileKey.ValueString(), err.Error())
	default:
		state.ID = types.StringValue(state.importID())
		resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
	}
}

// Update is never called with a change, because each attribute replaces the
// resource.
func (r *qualityProfileEditorResource) Update(_ context.Context, _ resource.UpdateRequest, resp *resource.UpdateResponse) {
	resp.Diagnostics.AddError("Cannot update a quality profile editor",
		"Each attribute of sonarqube_quality_profile_editor replaces the resource. This is a fault in the provider.")
}

// verifyEditorRemoved is a best-effort check, after RemoveQualityProfileEditor
// already answered success, that the editor lost the right on the profile
// with the key. The editor web services identify a profile by its name and
// its language, not by its key: between the lookup in withProfile and the
// remove call, someone who can rename the tracked profile and give a second
// profile of the same language the name that the call is about to use makes
// the call remove the right of that other profile, and still answer success.
// So verifyEditorRemoved reads the profile again by its key, which a rename
// does not change, and compares it with usedName and usedLanguage, the
// identity that the call just used: a mismatch means the call did not reach
// the tracked profile. It then asks client.HasQualityProfileEditor whether
// the editor still has the right there, and reads the profile by its key
// once more, in case the name moved again while that call ran. A profile or
// an organization that is gone by the time of a read has no right left to
// take, which is success. Any mismatch, or a right that still works, returns
// an error that wraps client.ErrNotFound, not because the profile is
// missing, but so that withProfile retries the whole call with the name that
// is current now. This catches a single swap, and a rename that stays in
// place, which is what the tests exercise. It does not close the race for
// good: because every editor web service names the profile, someone who
// renames the two profiles repeatedly, and restores the names around each
// read by key, can still make the removal and the search each reach a
// different profile while both reads by key agree, so success here is not a
// guarantee that the tracked profile lost the right.
func (r *qualityProfileEditorResource) verifyEditorRemoved(ctx context.Context, organization, key, usedName, usedLanguage string,
	editor client.PermissionPrincipal) error {
	readTracked := func() (*client.QualityProfile, error) {
		profile, err := r.client.GetQualityProfile(ctx, organization, "", key)
		switch {
		case errors.Is(err, client.ErrNotFound), errors.Is(err, client.ErrOrganizationNotFound):
			return nil, nil
		case err != nil:
			return nil, err
		case profile.Name != usedName || profile.Language != usedLanguage:
			return nil, fmt.Errorf("%w: the quality profile %s changed its name or its language during the removal",
				client.ErrNotFound, key)
		}
		return profile, nil
	}
	profile, err := readTracked()
	if err != nil || profile == nil {
		return err
	}
	has, err := r.client.HasQualityProfileEditor(ctx, organization, *profile, editor)
	if err != nil {
		return err
	}
	if has {
		return fmt.Errorf("%w: the editor still has the right on the quality profile %s after the removal", client.ErrNotFound, key)
	}
	_, err = readTracked()
	return err
}

// Delete takes the right from the editor. A missing organization or profile
// has no editors to remove. On a plan without editors, the server refuses the
// call and the editor keeps the right. A refresh does not find the editor
// there, so only a destroy with -refresh=false gets to this case. A
// successful RemoveQualityProfileEditor is not proof enough, because the call
// names the profile, not its key: verifyEditorRemoved checks, as far as the
// name-based web services allow, that the right is gone from the profile
// with the key before Delete reports success.
func (r *qualityProfileEditorResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state qualityProfileEditorResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	err := r.withProfile(ctx, state, func(profile client.QualityProfile) error {
		organization := state.Organization.ValueString()
		if err := r.client.RemoveQualityProfileEditor(ctx, organization, profile, state.editor()); err != nil {
			return err
		}
		return r.verifyEditorRemoved(ctx, organization, state.QualityProfileKey.ValueString(), profile.Name, profile.Language, state.editor())
	})
	switch {
	case err == nil || errors.Is(err, client.ErrNotFound) || errors.Is(err, client.ErrOrganizationNotFound):
		return
	case errors.Is(err, client.ErrEditorPlanRefused):
		resp.Diagnostics.AddWarning("Cannot take the right to edit the quality profile "+
			state.QualityProfileKey.ValueString()+" from "+state.editorName(),
			client.ErrEditorPlanRefused.Error()+", so SonarQube Cloud refuses the call, and the editor keeps the "+
				"right. Terraform removes the resource from the state. To remove the right, move the organization "+
				"back to the Enterprise plan, import the editor, and destroy it.")
		return
	}
	resp.Diagnostics.AddError("Cannot take the right to edit the quality profile "+state.QualityProfileKey.ValueString()+
		" from "+state.editorName(), err.Error())
}

// ImportState takes "<organization>/<quality_profile_key>/group/<group_name>"
// or "<organization>/<quality_profile_key>/user/<login>". An organization key
// and a profile key have no "/", but a group name can.
func (r *qualityProfileEditorResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	parts := strings.SplitN(req.ID, "/", 4)
	if len(parts) != 4 || !validate.OrganizationKeyPattern.MatchString(parts[0]) || parts[1] == "" || parts[3] == "" ||
		(parts[2] != "group" && parts[2] != "user") {
		resp.Diagnostics.AddError("Invalid quality profile editor import ID",
			"Use <organization>/<quality_profile_key>/group/<group_name> or <organization>/<quality_profile_key>/user/<login>.")
		return
	}
	principal := "group_name"
	if parts[2] == "user" {
		principal = "login"
	}
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("id"), req.ID)...)
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("organization"), parts[0])...)
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("quality_profile_key"), parts[1])...)
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root(principal), parts[3])...)
}
