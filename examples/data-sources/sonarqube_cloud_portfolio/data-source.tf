data "sonarqube_cloud_enterprise" "main" {
  key = "my-enterprise"
}

# Read a portfolio by its name. Exactly one root portfolio of the enterprise
# must have the name.
data "sonarqube_cloud_portfolio" "backend" {
  enterprise_id = data.sonarqube_cloud_enterprise.main.id
  name          = "Backend"
}

# Read a portfolio by its UUID.
data "sonarqube_cloud_portfolio" "frontend" {
  id = "00000000-0000-0000-0000-000000000000"
}

output "backend_portfolio_id" {
  value = data.sonarqube_cloud_portfolio.backend.id
}
