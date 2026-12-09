This resource manages the complete set of roles of one group or one user on
one root portfolio of a SonarQube Cloud enterprise. A destroy removes the
roles of this principal. It does not change other principals. The provider
must use a user token. Scoped organization tokens are not supported.

The roles are `admin`, `edit` and `view`. Each role is separate: `admin`
does not include `edit` or `view`. A change or a deletion of the portfolio
needs `edit`, so the token user must keep `edit` to manage the portfolio.

A sub-portfolio gets its roles from its root portfolio. Set `portfolio_id`
to a root portfolio.

## Grants from the permission template

When SonarQube Cloud creates a portfolio, it applies the default portfolio
permission template. The creator gets all the roles. If the principal
already has roles on the portfolio, create takes control of them. It
removes the roles that are not in `permissions`. Principals that no
resource manages keep their roles.

## Administrators

SonarQube Cloud refuses to remove `admin` from a user when no other user has
`admin`, directly or through a group. Give `admin` to another user first.

Without `admin`, the token user cannot read or change the roles. Thus the
apply or the destroy fails before it changes a role when:

- the token user removes its own `admin`.
- the token user removes `admin` from a group, and the token user does not
  have a direct `admin` role. The token user can have `admin` only through
  this group.

Keep `admin` in `permissions`, give the token user a direct `admin` role, or
use the token of another administrator.

The provider removes `admin` after the other roles, so the principal keeps
its authority until the last write. When a write fails after an earlier
write, the error tells how to get the roles back in the state.

Do not manage the roles of the token user in the configuration that manages
the portfolio. The creator gets all the roles from the template, and keeps
them until the portfolio is deleted. If the configuration already manages
them, a destroy fails. Then remove the resource from the state first, with a
`removed` block and `destroy = false` (Terraform 1.7 or later):

```terraform
removed {
  from = sonarqube_cloud_portfolio_permissions.me

  lifecycle {
    destroy = false
  }
}
```

## Delays

A role change shows some seconds later. When a refresh finds no roles, it
reads them again for about seven seconds.
