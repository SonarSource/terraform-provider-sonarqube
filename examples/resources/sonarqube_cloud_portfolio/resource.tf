data "sonarqube_cloud_enterprise" "main" {
  key = "my-enterprise"
}

# Select one branch of each project. Without branch, the main branch.
resource "sonarqube_cloud_portfolio" "backend" {
  enterprise_id = data.sonarqube_cloud_enterprise.main.id
  name          = "Backend"
  description   = "The services of the backend team"

  projects = [
    { key = "my-organization_payments" },
    { key = "my-organization_billing", branch = "release-2" },
  ]
}

# Select the projects that have a project tag.
resource "sonarqube_cloud_portfolio" "frontend" {
  enterprise_id = data.sonarqube_cloud_enterprise.main.id
  name          = "Frontend"
  tags          = ["frontend"]
}

# Select all the projects of organizations of the enterprise.
resource "sonarqube_cloud_portfolio" "organizations" {
  enterprise_id = data.sonarqube_cloud_enterprise.main.id
  name          = "All projects"
  organizations = ["my-organization", "my-second-organization"]
}

# Select the projects whose key matches a regular expression, on a branch.
resource "sonarqube_cloud_portfolio" "libraries" {
  enterprise_id      = data.sonarqube_cloud_enterprise.main.id
  name               = "Libraries"
  regular_expression = "^my-organization_lib-.*$"
  branch             = "develop"
}

# A root portfolio with sub-portfolios. parent names the key of another entry.
resource "sonarqube_cloud_portfolio" "company" {
  enterprise_id = data.sonarqube_cloud_enterprise.main.id
  name          = "Company"

  sub_portfolios = {
    backend = {
      name = "Backend"
      tags = ["backend"]
    }
    payments = {
      parent   = "backend"
      name     = "Payments"
      projects = [{ key = "my-organization_payments" }]
    }
    frontend = {
      name = "Frontend"
      tags = ["frontend"]
    }
  }
}
