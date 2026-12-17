package cloud

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"

	"github.com/SonarSource/terraform-provider-sonarqube/internal/client"
	"github.com/SonarSource/terraform-provider-sonarqube/internal/provider/providertest"
)

func organizationRemediationAgentSchema(t *testing.T) schema.Schema {
	t.Helper()
	resp := &resource.SchemaResponse{}
	NewOrganizationRemediationAgentResource().Schema(context.Background(), resource.SchemaRequest{}, resp)
	if resp.Diagnostics.HasError() {
		t.Fatalf("schema: %v", resp.Diagnostics)
	}
	return resp.Schema
}

func TestOrganizationRemediationAgentResourceSchema(t *testing.T) {
	t.Parallel()
	s := organizationRemediationAgentSchema(t)
	if err := s.ValidateImplementation(context.Background()); err != nil {
		t.Fatal(err)
	}
	if !s.Attributes["organization"].IsRequired() || !s.Attributes["pull_request_remediation"].IsRequired() {
		t.Error("organization and pull_request_remediation must be required")
	}
	// Null in the state tells that the configuration does not manage the
	// value, so the attribute is not computed.
	if !s.Attributes["manual_remediation"].IsOptional() || s.Attributes["manual_remediation"].IsComputed() {
		t.Error("manual_remediation must be optional and not computed")
	}
	eligible, ok := s.Attributes["organization_eligible"].(schema.BoolAttribute)
	if !ok || !eligible.IsComputed() || eligible.IsOptional() {
		t.Error("organization_eligible must be computed only")
	}
	// An apply that makes the organization eligible reads a new value, so the
	// plan must not copy the value of the state.
	if ok && len(eligible.PlanModifiers) != 0 {
		t.Error("organization_eligible must not keep the value of the state in the plan")
	}
	resp := &resource.MetadataResponse{}
	NewOrganizationRemediationAgentResource().Metadata(context.Background(), resource.MetadataRequest{ProviderTypeName: "sonarqube"}, resp)
	if resp.TypeName != "sonarqube_cloud_organization_remediation_agent" {
		t.Errorf("type name = %q", resp.TypeName)
	}
}

func TestOrganizationRemediationAgentResourceConfigureNeedsCloud(t *testing.T) {
	t.Parallel()
	r := &organizationRemediationAgentResource{}
	resp := &resource.ConfigureResponse{}
	r.Configure(context.Background(), resource.ConfigureRequest{ProviderData: client.New(client.Config{Product: client.ProductServer})}, resp)
	providertest.AssertDiagnosticsContain(t, resp.Diagnostics, "needs SonarQube Cloud")
}

// fakeOrganizationRemediationAgent serves one organization and its agent
// settings.
type fakeOrganizationRemediationAgent struct {
	pullRequests bool
	manual       bool
	notEligible  bool
	forbidden    bool
	missingOrg   bool
	patches      []map[string]any
}

func (f *fakeOrganizationRemediationAgent) start(t *testing.T) *client.Client {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(f.serve(t)))
	t.Cleanup(srv.Close)
	return providertest.NewCloudClient(srv)
}

const fakeRemediationAgentPath = "/fix-suggestions/organization-configs/organization-id"

func (f *fakeOrganizationRemediationAgent) serve(t *testing.T) func(http.ResponseWriter, *http.Request) {
	return func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/organizations/organizations":
			f.serveOrganization(w)
		case r.Method == http.MethodGet && r.URL.Path == fakeRemediationAgentPath:
			fmt.Fprintf(w, `{"id":"config-id","codeReviewAgent":{"organizationEligible":%t,"prWorkflowEnabled":%t,"delegateIssuesEnabled":%t}}`,
				!f.notEligible, f.pullRequests, f.manual)
		case r.Method == http.MethodPatch && r.URL.Path == fakeRemediationAgentPath:
			f.servePatch(t, w, r)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}
}

func (f *fakeOrganizationRemediationAgent) serveOrganization(w http.ResponseWriter) {
	if f.missingOrg {
		w.WriteHeader(http.StatusNotFound)
		return
	}
	w.Write([]byte(`[{"id":"organization-id","uuidV4":"organization-uuid","key":"my-org"}]`))
}

// servePatch records the patch and applies the fields that it carries.
func (f *fakeOrganizationRemediationAgent) servePatch(t *testing.T, w http.ResponseWriter, r *http.Request) {
	if f.notEligible || f.forbidden {
		w.WriteHeader(http.StatusForbidden)
		w.Write([]byte(`{"message":"forbidden"}`))
		return
	}
	var body struct {
		CodeReviewAgent map[string]any `json:"codeReviewAgent"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		t.Errorf("patch body: %v", err)
	}
	f.patches = append(f.patches, body.CodeReviewAgent)
	if v, ok := body.CodeReviewAgent["enabled"].(bool); ok {
		f.pullRequests = v
	}
	if v, ok := body.CodeReviewAgent["delegateIssuesEnabled"].(bool); ok {
		f.manual = v
	}
	w.Write([]byte(`{}`))
}

func organizationRemediationAgentPlan(t *testing.T, s schema.Schema, attributes map[string]any) tfsdk.Plan {
	t.Helper()
	values := map[string]any{"organization": "my-org"}
	for k, v := range attributes {
		values[k] = v
	}
	return tfsdk.Plan{Schema: s, Raw: bindingValue(t, s, values)}
}

// organizationRemediationAgentConfig is the configuration of a plan.
func organizationRemediationAgentConfig(t *testing.T, s schema.Schema, attributes map[string]any) tfsdk.Config {
	t.Helper()
	plan := organizationRemediationAgentPlan(t, s, attributes)
	return tfsdk.Config{Schema: s, Raw: plan.Raw}
}

// organizationRemediationAgentState is a state of the resource.
func organizationRemediationAgentState(t *testing.T, s schema.Schema, manual any) tfsdk.State {
	t.Helper()
	return tfsdk.State{Schema: s, Raw: bindingValue(t, s, map[string]any{
		"id": "my-org", "organization": "my-org", "pull_request_remediation": true,
		"manual_remediation": manual, "organization_eligible": true,
	})}
}

// sentManual reports whether the last patch carried manual remediation.
func sentManual(f *fakeOrganizationRemediationAgent) bool {
	if len(f.patches) == 0 {
		return false
	}
	_, sent := f.patches[len(f.patches)-1]["delegateIssuesEnabled"]
	return sent
}

func TestOrganizationRemediationAgentLifecycleAndDrift(t *testing.T) {
	instance := &fakeOrganizationRemediationAgent{}
	r := &organizationRemediationAgentResource{client: instance.start(t)}
	s := organizationRemediationAgentSchema(t)
	ctx := context.Background()
	attributes := map[string]any{"pull_request_remediation": true, "manual_remediation": true}

	created := &resource.CreateResponse{State: providertest.EmptyState(t, s)}
	r.Create(ctx, resource.CreateRequest{
		Plan:   organizationRemediationAgentPlan(t, s, attributes),
		Config: organizationRemediationAgentConfig(t, s, attributes),
	}, created)
	if created.Diagnostics.HasError() || !instance.pullRequests || !instance.manual {
		t.Fatalf("create: %v, fake %+v", created.Diagnostics, instance)
	}
	state := providertest.ReadModel[organizationRemediationAgentModel](t, created.State)
	if state.ID.ValueString() != "my-org" || !state.OrganizationEligible.ValueBool() {
		t.Errorf("state = %+v", state)
	}

	instance.manual = false
	drifted := &resource.ReadResponse{State: created.State}
	r.Read(ctx, resource.ReadRequest{State: created.State}, drifted)
	if drifted.Diagnostics.HasError() ||
		providertest.ReadModel[organizationRemediationAgentModel](t, drifted.State).ManualRemediation.ValueBool() {
		t.Fatalf("refresh did not report the outside change: %v", drifted.Diagnostics)
	}

	// The configuration manages manual remediation, so the destroy turns it
	// off too.
	instance.manual = true
	deleted := &resource.DeleteResponse{State: drifted.State}
	r.Delete(ctx, resource.DeleteRequest{State: drifted.State}, deleted)
	if deleted.Diagnostics.HasError() || instance.pullRequests || instance.manual {
		t.Errorf("delete: %v, fake %+v", deleted.Diagnostics, instance)
	}
}

func TestRemediationAgentOff(t *testing.T) {
	t.Parallel()
	for _, managed := range []bool{true, false} {
		change := remediationAgentOff(managed)
		if change.PullRequestRemediation == nil || *change.PullRequestRemediation {
			t.Errorf("managed=%t: pull request remediation is not turned off", managed)
		}
		if managed != (change.ManualRemediation != nil) || (managed && *change.ManualRemediation) {
			t.Errorf("managed=%t: manual remediation change = %v", managed, change.ManualRemediation)
		}
	}
}

// When the configuration leaves manual_remediation out, the patch does not
// carry it, and the state keeps it null.
func TestOrganizationRemediationAgentManualRemediationNotSet(t *testing.T) {
	instance := &fakeOrganizationRemediationAgent{manual: true}
	r := &organizationRemediationAgentResource{client: instance.start(t)}
	s := organizationRemediationAgentSchema(t)
	attributes := map[string]any{"pull_request_remediation": true}

	resp := &resource.CreateResponse{State: providertest.EmptyState(t, s)}
	r.Create(context.Background(), resource.CreateRequest{
		Plan:   organizationRemediationAgentPlan(t, s, attributes),
		Config: organizationRemediationAgentConfig(t, s, attributes),
	}, resp)
	if resp.Diagnostics.HasError() {
		t.Fatal(resp.Diagnostics)
	}
	if len(instance.patches) != 1 || sentManual(instance) {
		t.Errorf("patches = %v, want one without delegateIssuesEnabled", instance.patches)
	}
	if !providertest.ReadModel[organizationRemediationAgentModel](t, resp.State).ManualRemediation.IsNull() {
		t.Error("the state holds manual_remediation, which the configuration does not set")
	}
}

// The update decides from the configuration, not from the plan: a plan
// value that the configuration does not set is not sent.
func TestOrganizationRemediationAgentUpdateSendsTheConfiguration(t *testing.T) {
	instance := &fakeOrganizationRemediationAgent{pullRequests: true, manual: true}
	r := &organizationRemediationAgentResource{client: instance.start(t)}
	s := organizationRemediationAgentSchema(t)

	resp := &resource.UpdateResponse{State: organizationRemediationAgentState(t, s, false)}
	r.Update(context.Background(), resource.UpdateRequest{
		State:  organizationRemediationAgentState(t, s, false),
		Plan:   organizationRemediationAgentPlan(t, s, map[string]any{"pull_request_remediation": false, "manual_remediation": false}),
		Config: organizationRemediationAgentConfig(t, s, map[string]any{"pull_request_remediation": false}),
	}, resp)
	if resp.Diagnostics.HasError() {
		t.Fatal(resp.Diagnostics)
	}
	if sentManual(instance) || !instance.manual {
		t.Errorf("the update changed manual remediation, which the configuration does not set: %v", instance.patches)
	}
}

// Removing manual_remediation from the configuration stops managing it: the
// state becomes null, and the destroy leaves the value of the organization.
func TestOrganizationRemediationAgentStopManagingManualRemediation(t *testing.T) {
	instance := &fakeOrganizationRemediationAgent{pullRequests: true, manual: true}
	r := &organizationRemediationAgentResource{client: instance.start(t)}
	s := organizationRemediationAgentSchema(t)
	ctx := context.Background()
	attributes := map[string]any{"pull_request_remediation": true}

	updated := &resource.UpdateResponse{State: organizationRemediationAgentState(t, s, true)}
	r.Update(ctx, resource.UpdateRequest{
		State:  organizationRemediationAgentState(t, s, true),
		Plan:   organizationRemediationAgentPlan(t, s, attributes),
		Config: organizationRemediationAgentConfig(t, s, attributes),
	}, updated)
	if updated.Diagnostics.HasError() {
		t.Fatal(updated.Diagnostics)
	}
	if !providertest.ReadModel[organizationRemediationAgentModel](t, updated.State).ManualRemediation.IsNull() {
		t.Error("the state still manages manual_remediation")
	}

	// A refresh does not bring the value back into the state.
	refreshed := &resource.ReadResponse{State: updated.State}
	r.Read(ctx, resource.ReadRequest{State: updated.State}, refreshed)
	if refreshed.Diagnostics.HasError() ||
		!providertest.ReadModel[organizationRemediationAgentModel](t, refreshed.State).ManualRemediation.IsNull() {
		t.Fatalf("refresh: %v", refreshed.Diagnostics)
	}

	deleted := &resource.DeleteResponse{State: refreshed.State}
	r.Delete(ctx, resource.DeleteRequest{State: refreshed.State}, deleted)
	if deleted.Diagnostics.HasError() || instance.pullRequests || !instance.manual || sentManual(instance) {
		t.Errorf("delete: %v, fake %+v, patches %v", deleted.Diagnostics, instance, instance.patches)
	}
}

func TestOrganizationRemediationAgentCreateErrors(t *testing.T) {
	for _, tc := range []struct {
		name string
		fake fakeOrganizationRemediationAgent
		want string
	}{
		{"missing organization", fakeOrganizationRemediationAgent{missingOrg: true}, "Organization my-org not found"},
		{"not eligible", fakeOrganizationRemediationAgent{notEligible: true}, "must be eligible for the SonarQube Remediation Agent"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := &organizationRemediationAgentResource{client: tc.fake.start(t)}
			s := organizationRemediationAgentSchema(t)
			resp := &resource.CreateResponse{State: providertest.EmptyState(t, s)}
			attributes := map[string]any{"pull_request_remediation": true}
			r.Create(context.Background(), resource.CreateRequest{
				Plan:   organizationRemediationAgentPlan(t, s, attributes),
				Config: organizationRemediationAgentConfig(t, s, attributes),
			}, resp)
			providertest.AssertDiagnosticsContain(t, resp.Diagnostics, tc.want)
			if !resp.State.Raw.IsNull() {
				t.Error("a failed create wrote the state")
			}
		})
	}
}

func TestOrganizationRemediationAgentReadMissingOrganization(t *testing.T) {
	instance := &fakeOrganizationRemediationAgent{missingOrg: true}
	r := &organizationRemediationAgentResource{client: instance.start(t)}
	s := organizationRemediationAgentSchema(t)
	state := tfsdk.State{Schema: s, Raw: bindingValue(t, s, map[string]any{
		"id": "my-org", "organization": "my-org", "pull_request_remediation": true,
		"manual_remediation": false, "organization_eligible": true,
	})}
	resp := &resource.ReadResponse{State: state}
	r.Read(context.Background(), resource.ReadRequest{State: state}, resp)
	if resp.Diagnostics.HasError() || !resp.State.Raw.IsNull() || len(resp.Diagnostics.Warnings()) != 1 {
		t.Errorf("a missing organization did not remove the state with a warning: %v", resp.Diagnostics)
	}
}

// A destroy that cannot find the organization ends with a warning that names
// both causes: the organization was deleted, or the token cannot read it.
func TestOrganizationRemediationAgentDeleteMissingOrganization(t *testing.T) {
	instance := &fakeOrganizationRemediationAgent{missingOrg: true}
	r := &organizationRemediationAgentResource{client: instance.start(t)}
	s := organizationRemediationAgentSchema(t)
	state := tfsdk.State{Schema: s, Raw: bindingValue(t, s, map[string]any{
		"id": "my-org", "organization": "my-org", "pull_request_remediation": true,
		"manual_remediation": false, "organization_eligible": true,
	})}
	resp := &resource.DeleteResponse{State: state}
	r.Delete(context.Background(), resource.DeleteRequest{State: state}, resp)
	if resp.Diagnostics.HasError() || len(instance.patches) != 0 {
		t.Errorf("delete: %v, patches %v", resp.Diagnostics, instance.patches)
	}
	warnings := resp.Diagnostics.Warnings()
	if len(warnings) != 1 || !strings.Contains(warnings[0].Detail(), "was deleted, or the token cannot read it") {
		t.Errorf("warnings = %v, want one that names both causes", warnings)
	}
}

// A refusal for another reason than the eligibility, such as a missing
// permission, fails the destroy.
func TestOrganizationRemediationAgentDeleteRefused(t *testing.T) {
	instance := &fakeOrganizationRemediationAgent{forbidden: true}
	r := &organizationRemediationAgentResource{client: instance.start(t)}
	s := organizationRemediationAgentSchema(t)
	state := organizationRemediationAgentState(t, s, false)
	resp := &resource.DeleteResponse{State: state}
	r.Delete(context.Background(), resource.DeleteRequest{State: state}, resp)
	if !resp.Diagnostics.HasError() || !strings.Contains(resp.Diagnostics.Errors()[0].Detail(), "Administer permission on the organization") {
		t.Errorf("diagnostics = %v", resp.Diagnostics)
	}
}

// SonarQube Cloud refuses each change, also turning the agent off, for an
// organization that is no longer eligible, such as after the removal of its
// binding. The agent is then off, so the destroy ends with a warning.
func TestOrganizationRemediationAgentDeleteNotEligible(t *testing.T) {
	instance := &fakeOrganizationRemediationAgent{notEligible: true}
	r := &organizationRemediationAgentResource{client: instance.start(t)}
	s := organizationRemediationAgentSchema(t)
	state := organizationRemediationAgentState(t, s, false)
	resp := &resource.DeleteResponse{State: state}
	r.Delete(context.Background(), resource.DeleteRequest{State: state}, resp)
	if resp.Diagnostics.HasError() || len(resp.Diagnostics.Warnings()) != 1 {
		t.Fatalf("the destroy of an organization that is not eligible did not end with a warning: %v", resp.Diagnostics)
	}
	// The stored settings stay, so the warning must not say the agent is off.
	if detail := resp.Diagnostics.Warnings()[0].Detail(); !strings.Contains(detail, "on again when the organization is eligible again") {
		t.Errorf("the warning does not say that the stored settings stay: %s", detail)
	}
}

func TestOrganizationRemediationAgentImport(t *testing.T) {
	t.Parallel()
	s := organizationRemediationAgentSchema(t)
	resp := &resource.ImportStateResponse{State: providertest.EmptyState(t, s)}
	NewOrganizationRemediationAgentResource().(*organizationRemediationAgentResource).ImportState(
		context.Background(), resource.ImportStateRequest{ID: "my-org"}, resp)
	if resp.Diagnostics.HasError() {
		t.Fatal(resp.Diagnostics)
	}
	if got := providertest.ReadModel[organizationRemediationAgentModel](t, resp.State).Organization.ValueString(); got != "my-org" {
		t.Errorf("organization = %q", got)
	}
}
