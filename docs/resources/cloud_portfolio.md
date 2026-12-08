---
page_title: "sonarqube_cloud_portfolio Resource - SonarQube"
subcategory: "Portfolios"
description: |-
  This resource manages a root portfolio of a SonarQube Cloud enterprise. A
  portfolio shows the quality of the projects that it selects. The provider
  must use a user token. Scoped organization tokens are not supported.
---

# sonarqube_cloud_portfolio (Resource)

This resource manages a root portfolio of a SonarQube Cloud enterprise. A
portfolio shows the quality of the projects that it selects. The provider
must use a user token. Scoped organization tokens are not supported.

A portfolio selects projects in one of these ways:

* `projects`: one branch of each project, by project key and branch name.
* `tags`: the projects that have one of the project tags.
* `organizations`: all the projects of the organizations.
* `regular_expression`: the projects whose key matches the expression.

Set at most one of these attributes. When none is set, the portfolio selects
no projects. With `tags`, `organizations` or `regular_expression`, `branch`
selects a branch other than the main branch.

The provider checks that each branch of `projects` exists and is a
long-lived branch, and that each organization is in the enterprise. When a
selected project or branch is deleted, SonarQube Cloud removes it from the
portfolio, and the next plan shows the change. `projects` does not show the
projects that the token user cannot browse. Read gives a warning for them,
and an update keeps them selected. When the token user cannot browse any of
the selected projects, `projects` is null, and an update with no selection
attribute keeps the selection. To change this selection, give the token user
the Browse permission on the projects.

An update keeps a draft portfolio as a draft.

The creator of the portfolio gets all the permissions on it.

`sub_portfolios` manages the sub-portfolios at all depths. Each entry has a
key that only this configuration uses, and its own selection attributes.
`parent` names the key of the parent entry. Without `parent`, the entry is
under the root portfolio. A change of `name` or `parent` keeps the ID of the
sub-portfolio. A change of the key deletes the sub-portfolio and makes a new
one. When `sub_portfolios` is not set, Terraform does not manage the
sub-portfolios. An import sets `sub_portfolios` with the sub-portfolio IDs
as keys. Use these keys in the configuration, or Terraform makes the
sub-portfolios again with new IDs. Sub-portfolios are not available in all
enterprises. Without them, `sub_portfolios` gives an error. The rules for
the projects that the token user cannot browse apply to each sub-portfolio.

~> When `sub_portfolios` is set, Terraform deletes each sub-portfolio that
the map does not have, with its children. This includes sub-portfolios that
were made outside Terraform after the import. When the state does not have
`sub_portfolios` yet and the portfolio has sub-portfolios, the plan gives an
error. To keep them, remove the portfolio from the state and import it again.
When a sub-portfolio is made after the plan, the apply gives an error before
it changes the portfolio. Run `terraform plan` again.

~> A destroy or a replacement deletes the portfolio and all its
sub-portfolios, also those that were made outside Terraform.

## Example Usage

```terraform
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
```

<!-- schema generated by tfplugindocs -->
## Schema

### Required

- `enterprise_id` (String) UUID of the enterprise, such as `data.sonarqube_cloud_enterprise.main.id`. A change replaces the portfolio.
- `name` (String) Name of the portfolio. The name does not have to be unique.

### Optional

- `branch` (String) With `tags`, `organizations` or `regular_expression`, the name of the branch to select in each project. A project without this branch is left out. When it is not set, the portfolio selects the main branches.
- `description` (String) Description of the portfolio. The default is an empty string.
- `organizations` (Set of String) Keys of organizations of the enterprise. The portfolio selects all their projects.
- `projects` (Attributes Set) The project branches that the portfolio selects, one branch for each project. Only long-lived branches are permitted. (see [below for nested schema](#nestedatt--projects))
- `regular_expression` (String) The portfolio selects the projects of the enterprise whose key matches this regular expression.
- `sub_portfolios` (Attributes Map) The sub-portfolios at all depths, by a key that only this configuration uses. Each entry has its own selection attributes. When it is not set, Terraform does not manage the sub-portfolios. When it is set, Terraform deletes each sub-portfolio that it does not have, with the children of that sub-portfolio. (see [below for nested schema](#nestedatt--sub_portfolios))
- `tags` (Set of String) The portfolio selects the projects of the enterprise that have one of these project tags.

### Read-Only

- `id` (String) UUID of the portfolio.

<a id="nestedatt--projects"></a>
### Nested Schema for `projects`

Required:

- `key` (String) Key of the project. The project must be in an organization of the enterprise.

Optional:

- `branch` (String) Name of a long-lived branch of the project. When it is not set, the portfolio selects the main branch.


<a id="nestedatt--sub_portfolios"></a>
### Nested Schema for `sub_portfolios`

Required:

- `name` (String) Name of the portfolio. The name does not have to be unique.

Optional:

- `branch` (String) With `tags`, `organizations` or `regular_expression`, the name of the branch to select in each project. A project without this branch is left out. When it is not set, the portfolio selects the main branches.
- `description` (String) Description of the portfolio. The default is an empty string.
- `organizations` (Set of String) Keys of organizations of the enterprise. The portfolio selects all their projects.
- `parent` (String) Key of the parent entry in `sub_portfolios`. When it is not set, the parent is the root portfolio. A change moves the sub-portfolio, and the sub-portfolio keeps its ID.
- `projects` (Attributes Set) The project branches that the portfolio selects, one branch for each project. Only long-lived branches are permitted. (see [below for nested schema](#nestedatt--sub_portfolios--projects))
- `regular_expression` (String) The portfolio selects the projects of the enterprise whose key matches this regular expression.
- `tags` (Set of String) The portfolio selects the projects of the enterprise that have one of these project tags.

Read-Only:

- `id` (String) UUID of the sub-portfolio.

<a id="nestedatt--sub_portfolios--projects"></a>
### Nested Schema for `sub_portfolios.projects`

Required:

- `key` (String) Key of the project. The project must be in an organization of the enterprise.

Optional:

- `branch` (String) Name of a long-lived branch of the project. When it is not set, the portfolio selects the main branch.

## Import

Import is supported using the following syntax:

In Terraform v1.5.0 and later, the [`import` block](https://developer.hashicorp.com/terraform/language/import) can be used with the `id` attribute, for example:

```terraform
import {
  to = sonarqube_cloud_portfolio.backend
  id = "00000000-0000-0000-0000-000000000000"
}
```

The [`terraform import` command](https://developer.hashicorp.com/terraform/cli/commands/import) can be used, for example:

```shell
# Import with the UUID of a root portfolio. Sub-portfolios cannot be imported.
terraform import sonarqube_cloud_portfolio.backend 00000000-0000-0000-0000-000000000000
```
