package cloud_test

import (
	"errors"
	"fmt"
	"math/rand/v2"
	"os"
	"regexp"
	"slices"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"

	"github.com/SonarSource/terraform-provider-sonarqube/internal/acctest"
	"github.com/SonarSource/terraform-provider-sonarqube/internal/client"
)

const portfolioAddress = "sonarqube_cloud_portfolio.test"

func preCheckPortfolioEnterprise(t *testing.T) string {
	t.Helper()
	acctest.PreCheckDestructive(t)
	enterprise := os.Getenv(acctest.EnvTestEnterpriseKey)
	if enterprise == "" {
		t.Skipf("%s is not set. A portfolio needs an enterprise.", acctest.EnvTestEnterpriseKey)
	}
	return enterprise
}

// The test makes an organization with two projects and attaches it to the
// enterprise of SONARQUBE_TEST_ENTERPRISE_KEY.
func TestAccPortfolioResource(t *testing.T) {
	acctest.SkipWithSOT(t, acctest.SOTRefused)
	suffix := rand.Uint32()
	organization := fmt.Sprintf("%s%d", acctest.KeyPrefix, suffix)
	name := fmt.Sprintf("%sportfolio-%d", acctest.KeyPrefix, suffix)
	projectA, projectB := organization+"-a", organization+"-b"
	enterprise := os.Getenv(acctest.EnvTestEnterpriseKey)
	var id string

	base := fmt.Sprintf(`
resource "sonarqube_cloud_organization" "test" {
  key  = %[1]q
  name = "Terraform acceptance test"
}

data "sonarqube_cloud_enterprise" "test" {
  key = %[2]q
}

resource "sonarqube_cloud_enterprise_organization" "test" {
  enterprise_id = data.sonarqube_cloud_enterprise.test.id
  organization  = sonarqube_cloud_organization.test.key
}

resource "sonarqube_project" "a" {
  organization = sonarqube_cloud_enterprise_organization.test.organization
  key          = %[3]q
  name         = "Project A"
}

resource "sonarqube_project" "b" {
  organization = sonarqube_cloud_enterprise_organization.test.organization
  key          = %[4]q
  name         = "Project B"
}
`, organization, enterprise, projectA, projectB)
	portfolio := func(description, selection string) string {
		return base + fmt.Sprintf(`
resource "sonarqube_cloud_portfolio" "test" {
  enterprise_id = data.sonarqube_cloud_enterprise.test.id
  name          = %q
  description   = %q
%s
}
`, name, description, selection)
	}
	onlyA := portfolio("First", `  projects = [{ key = sonarqube_project.a.key }]`)
	bothProjects := portfolio("First", `  projects = [{ key = sonarqube_project.a.key }, { key = sonarqube_project.b.key }]`)
	read := func() (*client.Portfolio, error) { return readPortfolio(t, id) }
	byName := func(portfolioName, extra string) string {
		return fmt.Sprintf(`
data "sonarqube_cloud_portfolio" "by_name" {
  enterprise_id = data.sonarqube_cloud_enterprise.test.id
  name          = %q%s
}
`, portfolioName, extra)
	}
	// depends_on makes Terraform read by_name after it applies the resource.
	dataSources := byName(name, "\n  depends_on = [sonarqube_cloud_portfolio.test]") + `
data "sonarqube_cloud_portfolio" "by_id" {
  id = sonarqube_cloud_portfolio.test.id
}
`

	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { preCheckPortfolioEnterprise(t) },
		ProtoV6ProviderFactories: acctest.ProtoV6ProviderFactories,
		CheckDestroy: resource.ComposeAggregateTestCheckFunc(
			acctest.CheckGone("portfolio "+name, read),
			checkNoPortfolioNamed(t, enterprise, name),
			acctest.CheckOrganizationsDeleted(t, organization)),
		Steps: []resource.TestStep{
			{
				Config: onlyA,
				Check: resource.ComposeAggregateTestCheckFunc(
					func(s *terraform.State) error {
						id = s.RootModule().Resources[portfolioAddress].Primary.ID
						if id == "" {
							return errors.New("the portfolio has no id")
						}
						return nil
					},
					resource.TestCheckResourceAttr(portfolioAddress, "projects.#", "1"),
					resource.TestCheckNoResourceAttr(portfolioAddress, "projects.0.branch"),
					checkPortfolio(t, &id, client.PortfolioSelectionProjects, 1, ""),
				),
			},
			{
				ResourceName:      portfolioAddress,
				ImportState:       true,
				ImportStateVerify: true,
			},
			acctest.ImportError(portfolioAddress, "00000000-0000-4000-8000-000000000000", regexp.MustCompile(`Portfolio .* not found`)),
			{
				// A main branch that the configuration names keeps its name.
				Config: portfolio("First", `  projects = [{ key = sonarqube_project.a.key, branch = sonarqube_project.a.main_branch }]`),
				Check:  checkPortfolio(t, &id, client.PortfolioSelectionProjects, 1, ""),
			},
			{
				Config:      portfolio("First", `  projects = [{ key = sonarqube_project.a.key, branch = "no-such-branch" }]`),
				ExpectError: regexp.MustCompile(`Branch no-such-branch of the project .* not found`),
			},
			{
				Config:           bothProjects,
				ConfigPlanChecks: acctest.PlanAction(portfolioAddress, plancheck.ResourceActionUpdate),
				Check:            checkPortfolio(t, &id, client.PortfolioSelectionProjects, 2, ""),
			},
			{
				// SonarQube Cloud removes a deleted project from the portfolio.
				// The plan makes the project again and selects it again.
				PreConfig: func() {
					if err := acctest.Client().DeleteProject(t.Context(), projectB); err != nil {
						t.Fatal(err)
					}
					if err := acctest.WaitFor(func() (bool, error) {
						p, err := read()
						return err == nil && len(p.Projects) == 1, err
					}); err != nil {
						t.Fatalf("the deleted project stays in the portfolio: %v", err)
					}
				},
				Config: bothProjects,
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectResourceAction(portfolioAddress, plancheck.ResourceActionUpdate),
					plancheck.ExpectResourceAction("sonarqube_project.b", plancheck.ResourceActionCreate),
				}},
				Check: checkPortfolio(t, &id, client.PortfolioSelectionProjects, 2, ""),
			},
			{
				Config: portfolio("First", `  tags = ["tf-acc-test"]
  branch = "release"`),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckNoResourceAttr(portfolioAddress, "projects"),
					checkPortfolio(t, &id, client.PortfolioSelectionTags, -1, "release"),
				),
			},
			{
				Config: portfolio("First", `  organizations = [sonarqube_cloud_enterprise_organization.test.organization]`),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(portfolioAddress, "organizations.0", organization),
					checkPortfolio(t, &id, client.PortfolioSelectionOrganizations, -1, ""),
				),
			},
			{
				Config:      portfolio("First", fmt.Sprintf(`  organizations = [%q]`, organization+"-missing")),
				ExpectError: regexp.MustCompile(`Organization .* not found`),
			},
			{
				Config: portfolio("First", fmt.Sprintf(`  regular_expression = %q`, "^"+organization+"-.*$")),
				Check:  checkPortfolio(t, &id, client.PortfolioSelectionRegex, -1, ""),
			},
			{
				Config: portfolio("Second", ""),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(portfolioAddress, "description", "Second"),
					checkPortfolio(t, &id, client.PortfolioSelectionNone, -1, ""),
				),
			},
			{
				Config: portfolio("Second", "") + dataSources,
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttrPair("data.sonarqube_cloud_portfolio.by_id", "name", portfolioAddress, "name"),
					resource.TestCheckResourceAttr("data.sonarqube_cloud_portfolio.by_id", "description", "Second"),
					resource.TestCheckResourceAttrPair("data.sonarqube_cloud_portfolio.by_name", "id", portfolioAddress, "id"),
					resource.TestCheckNoResourceAttr("data.sonarqube_cloud_portfolio.by_name", "projects"),
				),
			},
			{
				// The read by name uses the list item, so check that it has the selection.
				Config: onlyA + dataSources,
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("data.sonarqube_cloud_portfolio.by_name", "projects.#", "1"),
					resource.TestCheckResourceAttrPair("data.sonarqube_cloud_portfolio.by_name", "projects.0.key", "sonarqube_project.a", "key"),
					resource.TestCheckResourceAttrPair("data.sonarqube_cloud_portfolio.by_id", "projects.0.key", "sonarqube_project.a", "key"),
				),
			},
			{
				Config:      portfolio("Second", "") + byName(name+"-missing", ""),
				ExpectError: regexp.MustCompile(`Portfolio .*-missing not found`),
			},
			{
				// Names are not unique. The read waits for the second
				// portfolio.
				Config: portfolio("Second", "") + fmt.Sprintf(`
resource "sonarqube_cloud_portfolio" "same_name" {
  enterprise_id = data.sonarqube_cloud_enterprise.test.id
  name          = %q
}
`, name) + byName(name, "\n  depends_on = [sonarqube_cloud_portfolio.same_name]"),
				ExpectError: regexp.MustCompile(`More than one portfolio is named`),
			},
		},
	})
}

// TestAccPortfolioResourceBranches selects a long-lived branch of the project
// of SONARQUBE_TEST_PORTFOLIO_PROJECT, and refuses a short-lived branch.
func TestAccPortfolioResourceBranches(t *testing.T) {
	acctest.SkipWithSOT(t, acctest.SOTRefused)
	enterprise := preCheckPortfolioEnterprise(t)
	project := os.Getenv(acctest.EnvTestPortfolioProject)
	if project == "" {
		t.Skipf("%s is not set. Only an analysis makes a branch.", acctest.EnvTestPortfolioProject)
	}
	branches, err := acctest.Client().ListProjectBranches(t.Context(), project)
	if err != nil {
		t.Fatalf("cannot read the branches of %s: %v", project, err)
	}
	long := slices.IndexFunc(branches, func(b client.ProjectBranch) bool { return !b.IsMain && b.Type == client.BranchTypeLong })
	short := slices.IndexFunc(branches, func(b client.ProjectBranch) bool { return b.Type != client.BranchTypeLong })
	if long < 0 || short < 0 {
		t.Fatalf("the project %s of %s needs a long-lived branch other than the main branch, and a short-lived branch",
			project, acctest.EnvTestPortfolioProject)
	}
	name := fmt.Sprintf("%sportfolio-%d", acctest.KeyPrefix, rand.Uint32())
	var id string
	config := func(branch string) string {
		return fmt.Sprintf(`
data "sonarqube_cloud_enterprise" "test" {
  key = %q
}

resource "sonarqube_cloud_portfolio" "test" {
  enterprise_id = data.sonarqube_cloud_enterprise.test.id
  name          = %q
  projects      = [{ key = %q, branch = %q }]
}
`, enterprise, name, project, branch)
	}

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.ProtoV6ProviderFactories,
		CheckDestroy: acctest.CheckGone("portfolio "+name, func() (*client.Portfolio, error) {
			return readPortfolio(t, id)
		}),
		Steps: []resource.TestStep{
			{
				Config:      config(branches[short].Name),
				ExpectError: regexp.MustCompile(`is not a long-lived branch`),
			},
			{
				Config: config(branches[long].Name),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(portfolioAddress, "projects.0.branch", branches[long].Name),
					func(s *terraform.State) error {
						id = s.RootModule().Resources[portfolioAddress].Primary.ID
						p, err := acctest.Client().GetPortfolio(t.Context(), id)
						if err != nil {
							return err
						}
						if len(p.Projects) != 1 || p.Projects[0].BranchID != branches[long].ID {
							return fmt.Errorf("the portfolio selects %+v, want the branch %s", p.Projects, branches[long].ID)
						}
						return nil
					},
				),
			},
			{
				ResourceName:      portfolioAddress,
				ImportState:       true,
				ImportStateVerify: true,
			},
		},
	})
}

// checkNoPortfolioNamed checks that the enterprise has no portfolio with the
// name. A step makes a second portfolio with the name of the first.
func checkNoPortfolioNamed(t *testing.T, enterpriseKey, name string) resource.TestCheckFunc {
	return func(*terraform.State) error {
		enterprise, err := acctest.Client().GetEnterpriseByKey(t.Context(), enterpriseKey)
		if err != nil {
			return err
		}
		portfolios, err := acctest.Client().ListPortfolios(t.Context(), enterprise.ID)
		if err != nil {
			return err
		}
		for _, p := range portfolios {
			if p.Name == name {
				return fmt.Errorf("the portfolio %s (%s) is not deleted", name, p.ID)
			}
		}
		return nil
	}
}

// readPortfolio reads the portfolio. Before the first apply, there is no
// portfolio to read.
func readPortfolio(t *testing.T, id string) (*client.Portfolio, error) {
	if id == "" {
		return nil, client.ErrNotFound
	}
	return acctest.Client().GetPortfolio(t.Context(), id)
}

// checkPortfolio reads the portfolio from the API. A negative projects skips
// the count of the selected projects.
func checkPortfolio(t *testing.T, id *string, selection string, projects int, branch string) resource.TestCheckFunc {
	return func(*terraform.State) error {
		p, err := acctest.Client().GetPortfolio(t.Context(), *id)
		switch {
		case err != nil:
			return err
		case p.Selection != selection:
			return fmt.Errorf("the selection is %q, want %q", p.Selection, selection)
		case projects >= 0 && len(p.Projects) != projects:
			return fmt.Errorf("the portfolio selects %d projects, want %d", len(p.Projects), projects)
		case p.BranchKey != branch:
			return fmt.Errorf("the branch is %q, want %q", p.BranchKey, branch)
		}
		return nil
	}
}
