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

SonarQube Cloud refuses to remove `admin` from the last user that has it,
also when a group has `admin`. Then the apply or the destroy fails, and the
other roles of the principal stay. Give `admin` to another user first.

## Delays

A role change shows some seconds later. When a refresh finds no roles, it
reads them again for about seven seconds.
