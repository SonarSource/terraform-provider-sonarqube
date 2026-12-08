package cloud_test

import (
	"fmt"
	"math/rand/v2"
	"os"
	"regexp"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/terraform"

	"github.com/SonarSource/terraform-provider-sonarqube/internal/acctest"
	"github.com/SonarSource/terraform-provider-sonarqube/internal/client"
)

// The sub-portfolios select by tag and by regular expression, so the test
// needs no projects.
func TestAccPortfolioResourceSubPortfolios(t *testing.T) {
	acctest.SkipWithSOT(t, acctest.SOTRefused)
	name := fmt.Sprintf("%sportfolio-%d", acctest.KeyPrefix, rand.Uint32())
	enterprise := os.Getenv(acctest.EnvTestEnterpriseKey)
	ids := map[string]string{}
	config := func(root, subPortfolios string) string {
		return fmt.Sprintf(`
data "sonarqube_cloud_enterprise" "test" {
  key = %q
}

resource "sonarqube_cloud_portfolio" "test" {
  enterprise_id = data.sonarqube_cloud_enterprise.test.id
  name          = %q
  tags          = ["tf-acc-test"]
%s
%s
}
`, enterprise, name, root, subPortfolios)
	}
	tree := `
  sub_portfolios = {
    a = { name = "A", tags = ["tf-acc-a"], branch = "release" }
    b = { name = "B", parent = "a" }
    c = { name = "C", regular_expression = "^tf-acc-c-.*$", branch = "release" }
  }`
	// b gets a new name and moves under c, a is removed, and c loses its branch.
	changed := `
  sub_portfolios = {
    b = { name = "B2", parent = "c" }
    c = { name = "C", regular_expression = "^tf-acc-c-.*$" }
  }`
	// d is a new key in a later apply, so its ID is unknown in the plan.
	added := `
  sub_portfolios = {
    b = { name = "B2", parent = "c" }
    c = { name = "C", regular_expression = "^tf-acc-c-.*$" }
    d = { name = "D", parent = "b" }
  }`
	read := func(key string) func() (*client.Portfolio, error) {
		return func() (*client.Portfolio, error) { return readPortfolio(t, ids[key]) }
	}

	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { preCheckPortfolioEnterprise(t) },
		ProtoV6ProviderFactories: acctest.ProtoV6ProviderFactories,
		CheckDestroy: resource.ComposeAggregateTestCheckFunc(
			acctest.CheckGone("portfolio "+name, read("root")),
			acctest.CheckGone("sub-portfolio B", read("b")),
			acctest.CheckGone("sub-portfolio C", read("c"))),
		Steps: []resource.TestStep{
			{
				Config: config(`  branch        = "release"`, tree),
				Check: resource.ComposeAggregateTestCheckFunc(
					saveIDs(ids, "a", "b", "c"),
					resource.TestCheckResourceAttr(portfolioAddress, "sub_portfolios.%", "3"),
					resource.TestCheckResourceAttr(portfolioAddress, "sub_portfolios.a.branch", "release"),
					resource.TestCheckResourceAttr(portfolioAddress, "sub_portfolios.b.description", ""),
					checkTree(t, ids, map[string]string{"a": "root", "b": "a", "c": "root"}, "release"),
				),
			},
			{
				// The root loses its branch, and the sub-portfolios stay.
				Config: config("", changed),
				Check: resource.ComposeAggregateTestCheckFunc(
					checkSameIDs(ids, "b", "c"),
					resource.TestCheckResourceAttr(portfolioAddress, "sub_portfolios.b.name", "B2"),
					checkTree(t, ids, map[string]string{"b": "c", "c": "root"}, ""),
					acctest.CheckGone("sub-portfolio A", read("a")),
				),
			},
			{
				Config: config("", added),
				Check: resource.ComposeAggregateTestCheckFunc(
					saveIDs(ids, "d"),
					checkSameIDs(ids, "b", "c"),
					checkTree(t, ids, map[string]string{"b": "c", "c": "root", "d": "b"}, ""),
				),
			},
			{
				Config: config("", changed),
				Check: resource.ComposeAggregateTestCheckFunc(
					checkTree(t, ids, map[string]string{"b": "c", "c": "root"}, ""),
					acctest.CheckGone("sub-portfolio D", read("d")),
				),
			},
			{
				// An import keys the sub-portfolios by ID.
				ResourceName:            portfolioAddress,
				ImportState:             true,
				ImportStateVerify:       true,
				ImportStateVerifyIgnore: []string{"sub_portfolios"},
				ImportStateCheck: func(states []*terraform.InstanceState) error {
					attributes := states[0].Attributes
					if attributes["sub_portfolios.%"] != "2" || attributes["sub_portfolios."+ids["b"]+".parent"] != ids["c"] {
						return fmt.Errorf("sub_portfolios after import = %v", attributes)
					}
					return nil
				},
			},
			{
				Config: config("", changed) + `
data "sonarqube_cloud_portfolio" "test" {
  id         = sonarqube_cloud_portfolio.test.id
  depends_on = [sonarqube_cloud_portfolio.test]
}
`,
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("data.sonarqube_cloud_portfolio.test", "sub_portfolios.%", "2"),
					func(s *terraform.State) error {
						attributes := s.RootModule().Resources["data.sonarqube_cloud_portfolio.test"].Primary.Attributes
						if got := attributes["sub_portfolios."+ids["b"]+".name"]; got != "B2" {
							return fmt.Errorf("the data source has the name %q for B", got)
						}
						return nil
					},
				),
			},
			{
				// Without sub_portfolios, Terraform does not manage them, and they stay.
				Config: config("", ""),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckNoResourceAttr(portfolioAddress, "sub_portfolios.%"),
					checkTree(t, ids, map[string]string{"b": "c", "c": "root"}, ""),
				),
			},
			{
				// A write of sub_portfolios would delete the sub-portfolios that
				// Terraform does not manage, so the plan refuses it.
				Config:      config("", `  sub_portfolios = { x = { name = "X" } }`),
				ExpectError: regexp.MustCompile(`The portfolio has sub-portfolios that Terraform does not manage`),
			},
		},
	})
}

// saveIDs keeps the ID of the root portfolio as "root" and the ID of each
// sub-portfolio by its key.
func saveIDs(ids map[string]string, keys ...string) resource.TestCheckFunc {
	return func(s *terraform.State) error {
		attributes := s.RootModule().Resources[portfolioAddress].Primary.Attributes
		ids["root"] = attributes["id"]
		for _, key := range keys {
			if ids[key] = attributes["sub_portfolios."+key+".id"]; ids[key] == "" {
				return fmt.Errorf("the sub-portfolio %s has no id", key)
			}
		}
		return nil
	}
}

// checkSameIDs checks that the sub-portfolios kept their IDs.
func checkSameIDs(ids map[string]string, keys ...string) resource.TestCheckFunc {
	return func(s *terraform.State) error {
		attributes := s.RootModule().Resources[portfolioAddress].Primary.Attributes
		for _, key := range keys {
			if got := attributes["sub_portfolios."+key+".id"]; got != ids[key] {
				return fmt.Errorf("the sub-portfolio %s has the id %s, want %s", key, got, ids[key])
			}
		}
		return nil
	}
}

// checkTree reads the tree with the API. parents has the key of the parent of
// each sub-portfolio, and branch is the branch of the root.
func checkTree(t *testing.T, ids, parents map[string]string, branch string) resource.TestCheckFunc {
	return func(*terraform.State) error {
		root, err := acctest.Client().GetPortfolioTree(t.Context(), ids["root"])
		if err != nil {
			return err
		}
		if root.BranchKey != branch {
			return fmt.Errorf("the root has the branch %q, want %q", root.BranchKey, branch)
		}
		got := map[string]string{}
		addParents(got, root.Children)
		if len(got) != len(parents) {
			return fmt.Errorf("the root has %d sub-portfolios, want %d", len(got), len(parents))
		}
		for key, parent := range parents {
			if got[ids[key]] != ids[parent] {
				return fmt.Errorf("the sub-portfolio %s has the parent %s, want %s", key, got[ids[key]], ids[parent])
			}
		}
		return nil
	}
}

// addParents adds the parent ID of each sub-portfolio of the tree.
func addParents(parents map[string]string, children []client.Portfolio) {
	for _, child := range children {
		parents[child.ID] = "no parent"
		if child.ParentPortfolioID != nil {
			parents[child.ID] = *child.ParentPortfolioID
		}
		addParents(parents, child.Children)
	}
}
