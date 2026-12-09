package cloud_test

import (
	"fmt"
	"math/rand/v2"
	"os"
	"regexp"
	"slices"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/terraform"

	"github.com/SonarSource/terraform-provider-sonarqube/internal/acctest"
	"github.com/SonarSource/terraform-provider-sonarqube/internal/client"
)

const portfolioPermissionsAddress = "sonarqube_cloud_portfolio_permissions.test"

// The test makes an organization of the enterprise of
// SONARQUBE_TEST_ENTERPRISE_KEY, with a group, and gives the group roles on
// a new portfolio.
func TestAccPortfolioPermissionsResource(t *testing.T) {
	acctest.SkipWithSOT(t, acctest.SOTRefused)
	suffix := rand.Uint32()
	organization := fmt.Sprintf("%s%d", acctest.KeyPrefix, suffix)
	name := fmt.Sprintf("%sportfolio-%d", acctest.KeyPrefix, suffix)
	enterprise := os.Getenv(acctest.EnvTestEnterpriseKey)
	var portfolioID, groupID string
	config := func(permissions, extra string) string {
		return fmt.Sprintf(`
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

resource "sonarqube_group" "test" {
  organization = sonarqube_cloud_enterprise_organization.test.organization
  name         = "portfolio-viewers"
}

resource "sonarqube_cloud_portfolio" "test" {
  enterprise_id = data.sonarqube_cloud_enterprise.test.id
  name          = %[3]q
  sub_portfolios = {
    child = { name = "Child" }
  }
}

%[4]s
%[5]s`, organization, enterprise, name, permissionsResource(permissions), extra)
	}
	readRoles := func() ([]string, error) { return readPortfolioGroupRoles(t, portfolioID, groupID) }

	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { preCheckPortfolioEnterprise(t) },
		ProtoV6ProviderFactories: acctest.ProtoV6ProviderFactories,
		CheckDestroy: resource.ComposeAggregateTestCheckFunc(
			acctest.CheckGone("roles of the group", readRoles),
			acctest.CheckOrganizationsDeleted(t, organization)),
		Steps: []resource.TestStep{
			{
				Config: config(`["view"]`, ""),
				Check: resource.ComposeAggregateTestCheckFunc(
					func(s *terraform.State) error {
						attributes := s.RootModule().Resources[portfolioPermissionsAddress].Primary.Attributes
						portfolioID, groupID = attributes["portfolio_id"], attributes["group_id"]
						return nil
					},
					resource.TestCheckResourceAttr(portfolioPermissionsAddress, "permissions.#", "1"),
					checkPortfolioGroupRoles(t, &portfolioID, &groupID, "view"),
				),
			},
			{
				Config: config(`["admin", "edit"]`, ""),
				Check:  checkPortfolioGroupRoles(t, &portfolioID, &groupID, "admin", "edit"),
			},
			{
				ResourceName:      portfolioPermissionsAddress,
				ImportState:       true,
				ImportStateVerify: true,
			},
			{
				Config: config(`["admin", "edit"]`, `
resource "sonarqube_cloud_portfolio_permissions" "child" {
  portfolio_id = sonarqube_cloud_portfolio.test.sub_portfolios.child.id
  group_id     = sonarqube_group.test.id
  permissions  = ["view"]
}
`),
				ExpectError: regexp.MustCompile(`A sub-portfolio gets its roles from its root portfolio`),
			},
			{
				// A destroy of the resource alone removes the roles, and the portfolio stays.
				Config: config("", ""),
				Check:  acctest.CheckGone("roles of the group", readRoles),
			},
		},
	})
}

// permissionsResource is the resource with the permissions, or no resource
// for an empty string.
func permissionsResource(permissions string) string {
	if permissions == "" {
		return ""
	}
	return fmt.Sprintf(`resource "sonarqube_cloud_portfolio_permissions" "test" {
  portfolio_id = sonarqube_cloud_portfolio.test.id
  group_id     = sonarqube_group.test.id
  permissions  = %s
}`, permissions)
}

// readPortfolioGroupRoles reads the role names of the group. No role, and a
// missing portfolio, match client.ErrNotFound.
func readPortfolioGroupRoles(t *testing.T, portfolioID, groupID string) ([]string, error) {
	if portfolioID == "" {
		return nil, client.ErrNotFound
	}
	roles, err := acctest.Client().GetPortfolioRoles(t.Context(), portfolioID, client.PortfolioPrincipal{Group: true, ID: groupID})
	if err != nil {
		return nil, err
	}
	if len(roles) == 0 {
		return nil, client.ErrNotFound
	}
	names := make([]string, len(roles))
	for i, role := range roles {
		names[i] = role.Name
	}
	slices.Sort(names)
	return names, nil
}

// checkPortfolioGroupRoles reads the roles of the group with the API. A role
// change shows some seconds later, so it waits for the roles.
func checkPortfolioGroupRoles(t *testing.T, portfolioID, groupID *string, want ...string) resource.TestCheckFunc {
	return func(*terraform.State) error {
		var got []string
		// No role yet is not an error: the roles can show later.
		err := acctest.WaitFor(func() (bool, error) {
			got, _ = readPortfolioGroupRoles(t, *portfolioID, *groupID)
			return slices.Equal(got, want), nil
		})
		if err != nil || !slices.Equal(got, want) {
			return fmt.Errorf("the group has the roles %v, want %v (%v)", got, want, err)
		}
		return nil
	}
}

// The token user manages its own roles on a new portfolio. It cannot remove
// its own admin role, so a destroy fails, and a removed block keeps the roles
// until the portfolio is deleted.
func TestAccPortfolioPermissionsTokenUser(t *testing.T) {
	acctest.SkipWithSOT(t, acctest.SOTRefused)
	name := fmt.Sprintf("%sportfolio-%d", acctest.KeyPrefix, rand.Uint32())
	enterprise := os.Getenv(acctest.EnvTestEnterpriseKey)
	var login, portfolioID string
	config := func(permissions string) string {
		resource := `
removed {
  from = sonarqube_cloud_portfolio_permissions.me
  lifecycle {
    destroy = false
  }
}`
		if permissions != "" {
			resource = fmt.Sprintf(`
resource "sonarqube_cloud_portfolio_permissions" "me" {
  portfolio_id = sonarqube_cloud_portfolio.test.id
  login        = %q
  permissions  = %s
}`, login, permissions)
		}
		return fmt.Sprintf(`
data "sonarqube_cloud_enterprise" "test" {
  key = %q
}

resource "sonarqube_cloud_portfolio" "test" {
  enterprise_id = data.sonarqube_cloud_enterprise.test.id
  name          = %q
}
%s`, enterprise, name, resource)
	}
	roles := func(want ...string) resource.TestCheckFunc {
		return func(s *terraform.State) error {
			portfolioID = s.RootModule().Resources["sonarqube_cloud_portfolio.test"].Primary.ID
			c := acctest.Client()
			userID, err := c.FindPortfolioUserID(t.Context(), portfolioID, login)
			if err != nil {
				return err
			}
			var got []string
			// A role change shows some seconds later.
			err = acctest.WaitFor(func() (bool, error) {
				current, err := c.GetPortfolioRoles(t.Context(), portfolioID, client.PortfolioPrincipal{ID: userID})
				got = got[:0]
				for _, role := range current {
					got = append(got, role.Name)
				}
				slices.Sort(got)
				return slices.Equal(got, want), err
			})
			if err != nil || !slices.Equal(got, want) {
				return fmt.Errorf("roles of %s = %v, want %v (%v)", login, got, want, err)
			}
			return nil
		}
	}
	tokenUserError := regexp.MustCompile(`The token user cannot remove its own admin role`)

	// The configurations need the login, so the checks run before the steps.
	preCheckPortfolioEnterprise(t)
	var err error
	if login, err = acctest.Client().CurrentUserLogin(t.Context()); err != nil {
		t.Fatal(err)
	}
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.ProtoV6ProviderFactories,
		CheckDestroy:             acctest.CheckGone("portfolio "+name, func() (*client.Portfolio, error) { return readPortfolio(t, portfolioID) }),
		Steps: []resource.TestStep{
			{Config: config(`["admin", "edit", "view"]`), Check: roles("admin", "edit", "view")},
			{Config: config(`["admin", "edit"]`), Check: roles("admin", "edit")},
			// The apply refuses the change before any write.
			{Config: config(`["edit"]`), ExpectError: tokenUserError},
			{Config: config(`["admin", "edit"]`), Destroy: true, ExpectError: tokenUserError},
			// The roles stay, and the post-test destroy deletes the portfolio.
			{Config: config(""), Check: roles("admin", "edit")},
		},
	})
}
