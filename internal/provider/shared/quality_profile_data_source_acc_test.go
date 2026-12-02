package shared_test

import (
	"fmt"
	"os"
	"regexp"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"

	"github.com/SonarSource/terraform-provider-sonarqube/internal/acctest"
)

func TestAccQualityProfileDataSourceMissingProfile(t *testing.T) {
	config := fmt.Sprintf(`data "sonarqube_quality_profile" "missing" {
  organization = %q
  language     = "java"
  name         = %q
}`, os.Getenv(acctest.EnvTestOrganization), acctest.MissingKey)
	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { acctest.PreCheck(t) },
		ProtoV6ProviderFactories: acctest.ProtoV6ProviderFactories,
		Steps: []resource.TestStep{{
			Config:      config,
			ExpectError: regexp.MustCompile(`Cannot find the quality profile ` + acctest.MissingKey),
		}},
	})
}
