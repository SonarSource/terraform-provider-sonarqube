package client

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strconv"
)

const (
	portfolioGroupRolesPath = "/enterprises/portfolio-group-roles"
	portfolioUsersPath      = "/enterprises/portfolio-users"
	organizationUsersPath   = "/organizations/users"
)

// The roles of a portfolio. Each role is separate: admin does not include
// edit, and a change of the portfolio needs edit.
const (
	PortfolioRoleAdmin = "admin"
	PortfolioRoleEdit  = "edit"
	PortfolioRoleView  = "view"
)

// PortfolioPrincipal is a group or a user of the enterprise, by UUID.
type PortfolioPrincipal struct {
	Group bool
	ID    string
}

// PortfolioRole is a role grant on a root portfolio. A remove takes its ID.
type PortfolioRole struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// GetPortfolioRoles returns the roles of the principal on the portfolio. A
// sub-portfolio shows the roles of its root. A missing portfolio matches
// ErrNotFound.
func (c *Client) GetPortfolioRoles(ctx context.Context, portfolioID string, principal PortfolioPrincipal) ([]PortfolioRole, error) {
	params := url.Values{"portfolioId": {portfolioID}, "pageSize": {"100"}}
	var roles []PortfolioRole
	if principal.Group {
		params.Set("groupIds", principal.ID)
		var result struct {
			Roles []struct {
				ID      string `json:"id"`
				GroupID string `json:"groupId"`
				Role    string `json:"role"`
			} `json:"portfolioGroupRoles"`
		}
		if err := c.apiGet(ctx, portfolioGroupRolesPath, params, &result); err != nil {
			return nil, err
		}
		for _, role := range result.Roles {
			if role.GroupID == principal.ID {
				roles = append(roles, PortfolioRole{ID: role.ID, Name: role.Role})
			}
		}
		return roles, nil
	}
	params.Set("userIds", principal.ID)
	var result struct {
		Users []struct {
			UserID string          `json:"userId"`
			Roles  []PortfolioRole `json:"roles"`
		} `json:"users"`
	}
	if err := c.apiGet(ctx, portfolioUsersPath, params, &result); err != nil {
		return nil, err
	}
	for _, user := range result.Users {
		if user.UserID == principal.ID {
			roles = append(roles, user.Roles...)
		}
	}
	return roles, nil
}

// AddPortfolioRole gives a role on a root portfolio. A role that the
// principal has already is success.
func (c *Client) AddPortfolioRole(ctx context.Context, portfolioID string, principal PortfolioPrincipal, role string) error {
	body := map[string]string{"portfolioId": portfolioID, "role": role}
	path := portfolioUsersPath
	if principal.Group {
		body["groupId"], path = principal.ID, portfolioGroupRolesPath
	} else {
		body["userId"] = principal.ID
	}
	return c.apiPost(ctx, path, body, nil)
}

// RemovePortfolioRole removes a role grant by its ID. A grant that is already
// gone is success.
func (c *Client) RemovePortfolioRole(ctx context.Context, principal PortfolioPrincipal, roleID string) error {
	path := portfolioUsersPath
	if principal.Group {
		path = portfolioGroupRolesPath
	}
	err := c.apiSend(ctx, http.MethodDelete, path+"/"+url.PathEscape(roleID), nil, nil, nil)
	if errors.Is(err, ErrNotFound) {
		return nil
	}
	return err
}

// PortfolioUserAdmins returns the UUIDs of the users that have the admin role
// on the portfolio. A group with admin is not in the list.
func (c *Client) PortfolioUserAdmins(ctx context.Context, portfolioID string) ([]string, error) {
	type userRoles struct {
		UserID string          `json:"userId"`
		Roles  []PortfolioRole `json:"roles"`
	}
	users, err := collectPages("portfolio user", func(page int) ([]userRoles, int, error) {
		params := url.Values{"portfolioId": {portfolioID}, "pageIndex": {strconv.Itoa(page)}, "pageSize": {"100"}}
		var result struct {
			Users []userRoles `json:"users"`
			Page  struct {
				Total int `json:"total"`
			} `json:"page"`
		}
		if err := c.apiGet(ctx, portfolioUsersPath, params, &result); err != nil {
			return nil, 0, err
		}
		return result.Users, result.Page.Total, nil
	})
	if err != nil {
		return nil, err
	}
	var admins []string
	for _, user := range users {
		if slices.ContainsFunc(user.Roles, func(r PortfolioRole) bool { return r.Name == PortfolioRoleAdmin }) {
			admins = append(admins, user.UserID)
		}
	}
	return admins, nil
}

// TokenUserLogin returns the login of the token user. The public token list
// always answers for the token user, and has the login.
func (c *Client) TokenUserLogin(ctx context.Context) (string, error) {
	var result struct {
		Login string `json:"login"`
	}
	if err := c.get(ctx, "/api/user_tokens/search", nil, &result); err != nil {
		return "", err
	}
	if result.Login == "" {
		return "", fmt.Errorf("the token list has no login")
	}
	return result.Login, nil
}

// IsLastPortfolioAdmin reports the 403 that refuses to remove admin from the
// last user that has it.
func IsLastPortfolioAdmin(err error) bool {
	var apiErr *APIError
	return errors.As(err, &apiErr) && hasMessagePrefix(apiErr.Messages, "Cannot remove the last user with role 'admin'")
}

// FindPortfolioUserID returns the UUID of the user with the exact login among
// the users that can get roles on the portfolio. The search matches part of
// the login and ignores case, so the login is compared here. No match matches
// ErrNotFound.
func (c *Client) FindPortfolioUserID(ctx context.Context, portfolioID, login string) (string, error) {
	type user struct {
		ID    string `json:"id"`
		Login string `json:"login"`
	}
	users, err := collectPages("user", func(page int) ([]user, int, error) {
		params := url.Values{"resourceType": {"portfolio"}, "resourceId": {portfolioID}, "q": {login},
			"pageIndex": {strconv.Itoa(page)}, "pageSize": {"100"}}
		var result struct {
			Users []user `json:"users"`
			Page  struct {
				Total int `json:"total"`
			} `json:"page"`
		}
		if err := c.apiGet(ctx, organizationUsersPath, params, &result); err != nil {
			return nil, 0, err
		}
		return result.Users, result.Page.Total, nil
	})
	if err != nil {
		return "", err
	}
	for _, u := range users {
		if u.Login == login {
			return u.ID, nil
		}
	}
	return "", fmt.Errorf("%w: no user of the enterprise has the login %q", ErrNotFound, login)
}
