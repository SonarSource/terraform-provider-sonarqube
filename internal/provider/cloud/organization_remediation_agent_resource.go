package cloud

import (
	"context"
	"errors"
	"net/http"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/SonarSource/terraform-provider-sonarqube/internal/client"
	"github.com/SonarSource/terraform-provider-sonarqube/internal/provider/configure"
)

var (
	_ resource.Resource                = &organizationRemediationAgentResource{}
	_ resource.ResourceWithConfigure   = &organizationRemediationAgentResource{}
	_ resource.ResourceWithImportState = &organizationRemediationAgentResource{}
)

// NewOrganizationRemediationAgentResource returns the
// sonarqube_cloud_organization_remediation_agent resource.
func NewOrganizationRemediationAgentResource() resource.Resource {
	return &organizationRemediationAgentResource{}
}

type organizationRemediationAgentResource struct {
	client *client.Client
}

type organizationRemediationAgentModel struct {
	ID                     types.String `tfsdk:"id"`
	Organization           types.String `tfsdk:"organization"`
	PullRequestRemediation types.Bool   `tfsdk:"pull_request_remediation"`
	ManualRemediation      types.Bool   `tfsdk:"manual_remediation"`
	OrganizationEligible   types.Bool   `tfsdk:"organization_eligible"`
}

func (r *organizationRemediationAgentResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_cloud_organization_remediation_agent"
}

func (r *organizationRemediationAgentResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		Description: "Turns the SonarQube Remediation Agent on or off for a SonarQube Cloud organization.\n\n" +
			"The organization must be eligible for the agent, as `organization_eligible` reports. SonarQube " +
			"Cloud refuses a change for an organization that is not eligible. " + remediationAgentRequirements +
			" This resource does not manage the requirements.\n\n" +
			"`terraform destroy` turns `pull_request_remediation` off, and `manual_remediation` too when the " +
			"configuration sets it. The other settings of the organization do not change. When the organization " +
			"is no longer eligible, SonarQube Cloud refuses the change, and the destroy only removes the resource " +
			"from the state, with a warning. SonarQube Cloud then reports the settings as off, but it keeps them, " +
			"and the agent is on again when the organization is eligible again.",
		Attributes: organizationSettingAttributes(map[string]schema.Attribute{
			"pull_request_remediation": schema.BoolAttribute{
				Required: true,
				Description: "Set to `true` to let the agent fix the issues that SonarQube Cloud finds in pull " +
					"requests, and to `false` to turn it off.",
			},
			"manual_remediation": schema.BoolAttribute{
				Optional: true,
				Description: "Set to `true` to let users send issues to the agent from SonarQube Cloud, and to " +
					"`false` to turn it off. When not set, the resource does not manage the value of the " +
					"organization: it does not change it, also on destroy, and the state holds no value. " +
					"An import does not set it either.",
			},
			"organization_eligible": schema.BoolAttribute{
				Computed:    true,
				Description: "Whether the organization may use the agent, as SonarQube Cloud reports it.",
			},
		}),
	}
}

func (r *organizationRemediationAgentResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	c, diagnostics := configure.CloudClient(req.ProviderData,
		"The sonarqube_cloud_organization_remediation_agent resource manages the SonarQube Remediation Agent")
	resp.Diagnostics.Append(diagnostics...)
	r.client = c
}

func (r *organizationRemediationAgentResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	r.apply(ctx, req.Plan, req.Config, &resp.State, &resp.Diagnostics)
}

func (r *organizationRemediationAgentResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	r.apply(ctx, req.Plan, req.Config, &resp.State, &resp.Diagnostics)
}

// apply writes the values of the configuration, then reads the settings back
// for the state. manual_remediation goes with the write only when the
// configuration sets it.
func (r *organizationRemediationAgentResource) apply(ctx context.Context, planned tfsdk.Plan, config tfsdk.Config, state *tfsdk.State, diagnostics *diag.Diagnostics) {
	var plan organizationRemediationAgentModel
	diagnostics.Append(planned.Get(ctx, &plan)...)
	var manual types.Bool
	diagnostics.Append(config.GetAttribute(ctx, path.Root("manual_remediation"), &manual)...)
	if diagnostics.HasError() {
		return
	}
	organization := plan.Organization.ValueString()

	// The endpoint takes the internal organization ID, which only a read of
	// the organization gives.
	org, ok := lookupOrganization(ctx, r.client, organization, path.Root("organization"), diagnostics)
	if !ok {
		return
	}
	change := client.RemediationAgentChange{PullRequestRemediation: plan.PullRequestRemediation.ValueBoolPointer()}
	if !manual.IsUnknown() && !manual.IsNull() {
		change.ManualRemediation = manual.ValueBoolPointer()
	}
	if err := r.client.UpdateOrganizationRemediationAgent(ctx, org.ID, change); err != nil {
		diagnostics.AddError("Cannot set the SonarQube Remediation Agent of the organization "+organization,
			remediationAgentDetail(err))
		return
	}
	settings, err := r.client.GetOrganizationRemediationAgent(ctx, org.ID)
	if err != nil {
		diagnostics.AddError("Cannot read the SonarQube Remediation Agent of the organization "+organization, err.Error())
		return
	}

	plan.ID = plan.Organization
	plan.ManualRemediation = manual
	plan.setFrom(settings)
	diagnostics.Append(state.Set(ctx, &plan)...)
}

func (r *organizationRemediationAgentResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state organizationRemediationAgentModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	organization := state.Organization.ValueString()

	org, ok := refreshOrganization(ctx, r.client, organization,
		"the SonarQube Remediation Agent settings of this organization", resp)
	if !ok {
		return
	}
	settings, err := r.client.GetOrganizationRemediationAgent(ctx, org.ID)
	if err != nil {
		resp.Diagnostics.AddError("Cannot read the SonarQube Remediation Agent of the organization "+organization, err.Error())
		return
	}
	state.ID = types.StringValue(organization)
	state.setFrom(settings)
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

// Delete turns pull_request_remediation off, and manual_remediation when the
// state manages it. The endpoint has no reset.
func (r *organizationRemediationAgentResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state organizationRemediationAgentModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	organization := state.Organization.ValueString()

	org, err := r.client.GetOrganization(ctx, organization)
	if err != nil {
		if errors.Is(err, client.ErrNotFound) {
			resp.Diagnostics.AddWarning("The organization "+organization+" was not found",
				"Terraform removes the SonarQube Remediation Agent settings of this organization from the state. "+
					"The organization was deleted, or the token cannot read it any more. In the second case, "+
					"the agent keeps its settings, and can still be on.")
			return
		}
		resp.Diagnostics.AddError("Cannot read the organization "+organization, err.Error())
		return
	}
	err = r.client.UpdateOrganizationRemediationAgent(ctx, org.ID, remediationAgentOff(!state.ManualRemediation.IsNull()))
	if err == nil {
		return
	}
	// SonarQube Cloud refuses each change for an organization that is not
	// eligible, also one that turns the agent off. It then reports the
	// settings as off, but keeps them for when the organization is eligible
	// again.
	if client.IsStatus(err, http.StatusForbidden) {
		settings, readErr := r.client.GetOrganizationRemediationAgent(ctx, org.ID)
		if readErr == nil && !settings.Eligible {
			resp.Diagnostics.AddWarning("SonarQube Remediation Agent not turned off",
				"The organization "+organization+" is no longer eligible for the SonarQube Remediation Agent, "+
					"so SonarQube Cloud refuses changes to it. The resource is removed from the state. "+
					"SonarQube Cloud reports the settings as off, but it keeps them: the agent is on again "+
					"when the organization is eligible again. Then turn it off in SonarQube Cloud. "+
					remediationAgentRequirements)
			return
		}
	}
	resp.Diagnostics.AddError("Cannot turn off the SonarQube Remediation Agent of the organization "+organization,
		remediationAgentDetail(err))
}

// remediationAgentOff is the change of a destroy: pull request remediation
// off, and manual remediation off when the configuration managed it.
func remediationAgentOff(manualManaged bool) client.RemediationAgentChange {
	off := false
	change := client.RemediationAgentChange{PullRequestRemediation: &off}
	if manualManaged {
		change.ManualRemediation = &off
	}
	return change
}

// setFrom copies the settings into the model. manual_remediation stays null
// when the resource does not manage it.
func (m *organizationRemediationAgentModel) setFrom(settings client.RemediationAgentSettings) {
	m.PullRequestRemediation = types.BoolValue(settings.PullRequestRemediation)
	if !m.ManualRemediation.IsNull() {
		m.ManualRemediation = types.BoolValue(settings.ManualRemediation)
	}
	m.OrganizationEligible = types.BoolValue(settings.Eligible)
}

// remediationAgentDetail explains a refusal of a write.
func remediationAgentDetail(err error) string {
	if !client.IsStatus(err, http.StatusForbidden) {
		return err.Error()
	}
	return err.Error() + "\n\nThe organization must be eligible for the SonarQube Remediation Agent. " +
		remediationAgentRequirements + " The token must also have the Administer permission on the organization."
}

// remediationAgentRequirements points to the public documentation of the
// requirements, which the provider does not check itself.
const remediationAgentRequirements = "The requirements are in the SonarQube Cloud documentation: " +
	"https://docs.sonarsource.com/sonarqube-cloud/administering-sonarcloud/ai-features/administer-remediation-agent"

func (r *organizationRemediationAgentResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	resource.ImportStatePassthroughID(ctx, path.Root("organization"), req, resp)
}
