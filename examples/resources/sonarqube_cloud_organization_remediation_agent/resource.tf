# The SonarQube Remediation Agent fixes the issues found in pull requests, and
# users can send issues to it. The organization must be eligible for the
# agent: here, it is bound to GitHub and attached to an enterprise.
resource "sonarqube_cloud_organization" "example" {
  key  = "my-organization"
  name = "My organization"
}

# See sonarqube_cloud_organization_binding for the installation identifier.
resource "sonarqube_cloud_organization_binding" "example" {
  organization_key = sonarqube_cloud_organization.example.key
  installation_id  = "12345678"
}

data "sonarqube_cloud_enterprise" "example" {
  key = "my-enterprise"
}

resource "sonarqube_cloud_enterprise_organization" "example" {
  enterprise_id = data.sonarqube_cloud_enterprise.example.id
  organization  = sonarqube_cloud_organization.example.key
}

# The destroy of this resource turns both settings off. The reference and
# depends_on make it run before the attachment and the binding go, while the
# organization is still eligible: SonarQube Cloud refuses any change for an
# organization that is not eligible.
resource "sonarqube_cloud_organization_remediation_agent" "example" {
  organization             = sonarqube_cloud_enterprise_organization.example.organization
  pull_request_remediation = true
  manual_remediation       = true

  depends_on = [sonarqube_cloud_organization_binding.example]
}
