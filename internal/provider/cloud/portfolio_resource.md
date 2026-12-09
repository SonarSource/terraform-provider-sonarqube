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
portfolio, and the next plan shows the change.

The creator of the portfolio gets all the permissions on it.

`sub_portfolios` manages the sub-portfolios at all depths. Each entry has a
key that only this configuration uses, and its own selection attributes.
`parent` names the key of the parent entry. Without `parent`, the entry is
under the root portfolio. A change of `name` or `parent` keeps the ID of the
sub-portfolio. A change of the key deletes the sub-portfolio and makes a new
one. When `sub_portfolios` is not set, Terraform does not manage the
sub-portfolios. An import sets `sub_portfolios` with the sub-portfolio IDs
as keys. Use these keys in the configuration, or Terraform makes the
sub-portfolios again with new IDs.

~> When `sub_portfolios` is set, Terraform deletes each sub-portfolio that
the map does not have, with its children. This includes sub-portfolios that
were made outside Terraform. To keep them, import the portfolio first.

~> A destroy or a replacement deletes the portfolio and all its
sub-portfolios, also those that were made outside Terraform.
