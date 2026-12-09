data "sonarqube_group" "developers" {
  organization = "my-organization"
  name         = "Developers"
}

# The group can see and change the portfolio.
resource "sonarqube_cloud_portfolio_permissions" "developers" {
  portfolio_id = sonarqube_cloud_portfolio.backend.id
  group_id     = data.sonarqube_group.developers.id
  permissions  = ["view", "edit"]
}

# The user can see the portfolio and give its roles.
resource "sonarqube_cloud_portfolio_permissions" "lead" {
  portfolio_id = sonarqube_cloud_portfolio.backend.id
  login        = "team-lead@github"
  permissions  = ["admin", "view"]
}
