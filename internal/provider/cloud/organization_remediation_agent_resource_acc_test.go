package cloud_test

import (
	"fmt"
	"math/rand/v2"
	"os"
	"regexp"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"

	"github.com/SonarSource/terraform-provider-sonarqube/internal/acctest"
	"github.com/SonarSource/terraform-provider-sonarqube/internal/client"
)

const organizationRemediationAgentAddress = "sonarqube_cloud_organization_remediation_agent.test"

// To make the organization eligible for the agent, the test binds it to the
// installation of SONARQUBE_TEST_GITHUB_INSTALLATION_ID and attaches it to the
// enterprise of SONARQUBE_TEST_ENTERPRISE_KEY. The delete of the organization
// at the end removes the binding, so the installation is free again.
func TestAccOrganizationRemediationAgentResource(t *testing.T) {
	acctest.SkipWithSOT(t, acctest.SOTNewOrganization)
	organization := fmt.Sprintf("%s%d", acctest.KeyPrefix, rand.Uint32())
	enterprise := os.Getenv(acctest.EnvTestEnterpriseKey)
	installationID := os.Getenv(acctest.EnvTestInstallationID)

	resource.Test(t, resource.TestCase{
		PreCheck: func() {
			acctest.PreCheckBinding(t)
			if enterprise == "" {
				t.Skipf("%s is not set. The agent needs an organization on the Enterprise plan.", acctest.EnvTestEnterpriseKey)
			}
		},
		ProtoV6ProviderFactories: acctest.ProtoV6ProviderFactories,
		CheckDestroy:             acctest.CheckOrganizationsDeleted(t, organization),
		Steps: []resource.TestStep{
			{
				Config: testAccOrganizationRemediationAgentConfig(organization, enterprise, installationID, "true", "false"),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(organizationRemediationAgentAddress, "id", organization),
					resource.TestCheckResourceAttr(organizationRemediationAgentAddress, "pull_request_remediation", "true"),
					resource.TestCheckResourceAttr(organizationRemediationAgentAddress, "manual_remediation", "false"),
					resource.TestCheckResourceAttr(organizationRemediationAgentAddress, "organization_eligible", "true"),
					testAccCheckOrganizationRemediationAgent(t, organization, true, false),
				),
			},
			{
				ResourceName:      organizationRemediationAgentAddress,
				ImportState:       true,
				ImportStateId:     organization,
				ImportStateVerify: true,
				// An import does not manage manual_remediation.
				ImportStateVerifyIgnore: []string{"manual_remediation"},
			},
			{
				// A change outside of Terraform shows in the next plan, and
				// the apply sets the value of the configuration again.
				PreConfig: func() {
					org, err := acctest.Client().GetOrganization(t.Context(), organization)
					if err != nil {
						t.Fatalf("cannot read the organization: %v", err)
					}
					off := false
					if err := acctest.Client().UpdateOrganizationRemediationAgent(t.Context(), org.ID,
						client.RemediationAgentChange{PullRequestRemediation: &off}); err != nil {
						t.Fatalf("cannot change the agent outside of Terraform: %v", err)
					}
				},
				Config:           testAccOrganizationRemediationAgentConfig(organization, enterprise, installationID, "true", "false"),
				ConfigPlanChecks: acctest.PlanAction(organizationRemediationAgentAddress, plancheck.ResourceActionUpdate),
				Check:            testAccCheckOrganizationRemediationAgent(t, organization, true, false),
			},
			{
				Config: testAccOrganizationRemediationAgentConfig(organization, enterprise, installationID, "true", "true"),
				Check:  testAccCheckOrganizationRemediationAgent(t, organization, true, true),
			},
			{
				// Without manual_remediation in the configuration, the
				// resource stops managing it, and the value stays.
				Config:           testAccOrganizationRemediationAgentConfig(organization, enterprise, installationID, "true", ""),
				ConfigPlanChecks: acctest.PlanAction(organizationRemediationAgentAddress, plancheck.ResourceActionUpdate),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckNoResourceAttr(organizationRemediationAgentAddress, "manual_remediation"),
					testAccCheckOrganizationRemediationAgent(t, organization, true, true),
				),
			},
			{
				// The destroy of the resource turns pull request remediation
				// off, leaves manual remediation, and keeps the organization.
				Config:           testAccOrganizationRemediationAgentConfig(organization, enterprise, installationID, "", ""),
				ConfigPlanChecks: acctest.PlanAction(organizationRemediationAgentAddress, plancheck.ResourceActionDestroy),
				Check:            testAccCheckOrganizationRemediationAgent(t, organization, false, true),
			},
		},
	})
}

// A new organization, on the Free plan and not bound, is refused.
func TestAccOrganizationRemediationAgentResourceNotEligible(t *testing.T) {
	acctest.SkipWithSOT(t, acctest.SOTNewOrganization)
	organization := fmt.Sprintf("%s%d", acctest.KeyPrefix, rand.Uint32())

	resource.ParallelTest(t, resource.TestCase{
		PreCheck:                 func() { acctest.PreCheckDestructive(t) },
		ProtoV6ProviderFactories: acctest.ProtoV6ProviderFactories,
		CheckDestroy:             acctest.CheckOrganizationsDeleted(t, organization),
		Steps: []resource.TestStep{
			{
				Config: fmt.Sprintf(`
resource "sonarqube_cloud_organization" "test" {
  key  = %q
  name = "Terraform acceptance test"
}

resource "sonarqube_cloud_organization_remediation_agent" "test" {
  organization             = sonarqube_cloud_organization.test.key
  pull_request_remediation = true
}
`, organization),
				ExpectError: regexp.MustCompile(`must be eligible for the SonarQube Remediation Agent`),
			},
		},
	})
}

// testAccCheckOrganizationRemediationAgent reads the settings from the API.
func testAccCheckOrganizationRemediationAgent(t *testing.T, organization string, pullRequests, manual bool) resource.TestCheckFunc {
	return func(*terraform.State) error {
		org, err := acctest.Client().GetOrganization(t.Context(), organization)
		if err != nil {
			return err
		}
		got, err := acctest.Client().GetOrganizationRemediationAgent(t.Context(), org.ID)
		if err != nil {
			return err
		}
		if got.PullRequestRemediation != pullRequests || got.ManualRemediation != manual {
			return fmt.Errorf("the agent of %s is %+v, want pull requests %t and manual %t", organization, got, pullRequests, manual)
		}
		return nil
	}
}

// testAccOrganizationRemediationAgentConfig makes the organization, binds it,
// attaches it to the enterprise, and manages the agent when pullRequests is
// not empty. An empty manual leaves manual_remediation out.
func testAccOrganizationRemediationAgentConfig(organization, enterprise, installationID, pullRequests, manual string) string {
	config := fmt.Sprintf(`
resource "sonarqube_cloud_organization" "test" {
  key  = %[1]q
  name = "Terraform acceptance test"
}

resource "sonarqube_cloud_organization_binding" "test" {
  organization_key = sonarqube_cloud_organization.test.key
  installation_id  = %[3]q
}

data "sonarqube_cloud_enterprise" "test" {
  key = %[2]q
}

resource "sonarqube_cloud_enterprise_organization" "test" {
  enterprise_id = data.sonarqube_cloud_enterprise.test.id
  organization  = sonarqube_cloud_organization.test.key
}
`, organization, enterprise, installationID)
	if pullRequests == "" {
		return config
	}
	manualLine := ""
	if manual != "" {
		manualLine = "manual_remediation       = " + manual
	}
	return config + fmt.Sprintf(`
resource "sonarqube_cloud_organization_remediation_agent" "test" {
  organization             = sonarqube_cloud_enterprise_organization.test.organization
  pull_request_remediation = %s
  %s

  depends_on = [sonarqube_cloud_organization_binding.test]
}
`, pullRequests, manualLine)
}
