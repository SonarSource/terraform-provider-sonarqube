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

~> A destroy or a replacement deletes the portfolio and all its
sub-portfolios, also those that were made outside Terraform.
