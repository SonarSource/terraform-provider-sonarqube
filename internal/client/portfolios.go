package client

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strconv"
)

const portfoliosPath = "/enterprises/portfolios"

// The project selection modes of a portfolio.
const (
	PortfolioSelectionProjects      = "projects"
	PortfolioSelectionTags          = "tags"
	PortfolioSelectionOrganizations = "organizations"
	PortfolioSelectionRegex         = "regex"
	PortfolioSelectionNone          = "none"
)

// Portfolio is a SonarQube Cloud portfolio. Only the fields of the selection
// mode have values.
type Portfolio struct {
	ID                string             `json:"id"`
	EnterpriseID      string             `json:"enterpriseId"`
	RootPortfolioID   string             `json:"rootPortfolioId"`
	ParentPortfolioID *string            `json:"parentPortfolioId"`
	Name              string             `json:"name"`
	Description       string             `json:"description"`
	Selection         string             `json:"selection"`
	Tags              []string           `json:"tags"`
	Projects          []PortfolioProject `json:"projects"`
	OrganizationIDs   []string           `json:"organizationIds"`
	RegularExpression string             `json:"regularExpression"`
	BranchKey         string             `json:"branchKey"`
}

// PortfolioProject is a selected branch. ProjectID is the UUID of the project,
// which is also the ID of its main branch.
type PortfolioProject struct {
	ProjectID string `json:"id,omitempty"`
	BranchID  string `json:"branchId"`
}

// IsAutomaticSelection reports a mode that selects the projects by a rule.
// Only these modes take a branch name.
func IsAutomaticSelection(selection string) bool {
	return selection == PortfolioSelectionTags || selection == PortfolioSelectionOrganizations ||
		selection == PortfolioSelectionRegex
}

// PortfolioDefinition is what a create or an update writes. Only the fields of
// the selection mode are sent. BranchIDs are branch IDs and OrganizationIDs
// are UUIDv4 identifiers: the server drops one that it does not know, and
// gives 200. Branch is the branch name of an automatic mode.
type PortfolioDefinition struct {
	Name              string
	Description       string
	Selection         string
	Tags              []string
	BranchIDs         []string
	OrganizationIDs   []string
	RegularExpression string
	Branch            string
}

type portfolioBody struct {
	EnterpriseID      string             `json:"enterpriseId,omitempty"`
	Name              string             `json:"name"`
	Description       string             `json:"description"`
	Selection         string             `json:"selection"`
	Tags              []string           `json:"tags,omitempty"`
	Projects          []PortfolioProject `json:"projects,omitempty"`
	OrganizationIDs   []string           `json:"organizationIds,omitempty"`
	RegularExpression string             `json:"regularExpression,omitempty"`
	BranchKey         *string            `json:"branchKey,omitempty"`
	// IsDraft is set only on create. An update without it keeps a draft, and
	// false would publish it.
	IsDraft *bool `json:"isDraft,omitempty"`
}

// body always has the selection: without it, the server ignores the fields of
// the mode. A change of the selection clears the fields of the old mode, but an
// update must send an empty branchKey to clear the branch.
func (d PortfolioDefinition) body(enterpriseID string, update bool) portfolioBody {
	body := portfolioBody{EnterpriseID: enterpriseID, Name: d.Name, Description: d.Description, Selection: d.Selection}
	if !update {
		isDraft := false
		body.IsDraft = &isDraft
	}
	switch d.Selection {
	case PortfolioSelectionProjects:
		for _, id := range d.BranchIDs {
			body.Projects = append(body.Projects, PortfolioProject{BranchID: id})
		}
	case PortfolioSelectionTags:
		body.Tags = d.Tags
	case PortfolioSelectionOrganizations:
		body.OrganizationIDs = d.OrganizationIDs
	case PortfolioSelectionRegex:
		body.RegularExpression = d.RegularExpression
	}
	if IsAutomaticSelection(d.Selection) && (update || d.Branch != "") {
		body.BranchKey = &d.Branch
	}
	return body
}

// CreatePortfolio creates a root portfolio in an enterprise.
func (c *Client) CreatePortfolio(ctx context.Context, enterpriseID string, definition PortfolioDefinition) (*Portfolio, error) {
	var result Portfolio
	if err := c.apiPost(ctx, portfoliosPath, definition.body(enterpriseID, false), &result); err != nil {
		return nil, err
	}
	return &result, nil
}

// GetPortfolio reads a portfolio by its UUID. A 404 matches ErrNotFound.
func (c *Client) GetPortfolio(ctx context.Context, id string) (*Portfolio, error) {
	var result Portfolio
	if err := c.apiGet(ctx, portfoliosPath+"/"+url.PathEscape(id), nil, &result); err != nil {
		return nil, err
	}
	return &result, nil
}

// ListPortfolios returns the root portfolios of an enterprise that the token
// user can see.
func (c *Client) ListPortfolios(ctx context.Context, enterpriseID string) ([]Portfolio, error) {
	return collectPages("portfolio", func(page int) ([]Portfolio, int, error) {
		params := url.Values{"enterpriseId": {enterpriseID}, "pageIndex": {strconv.Itoa(page)}, "pageSize": {"100"}}
		var result struct {
			Portfolios []Portfolio `json:"portfolios"`
			Page       struct {
				Total int `json:"total"`
			} `json:"page"`
		}
		if err := c.apiGet(ctx, portfoliosPath, params, &result); err != nil {
			return nil, 0, err
		}
		return result.Portfolios, result.Page.Total, nil
	})
}

// UpdatePortfolio changes a portfolio. The children of a root portfolio stay.
func (c *Client) UpdatePortfolio(ctx context.Context, id string, definition PortfolioDefinition) (*Portfolio, error) {
	var result Portfolio
	if err := c.apiPatch(ctx, portfoliosPath+"/"+url.PathEscape(id), definition.body("", true), &result); err != nil {
		return nil, err
	}
	return &result, nil
}

// DeletePortfolio deletes a portfolio and its children. A portfolio that is
// already gone is success.
func (c *Client) DeletePortfolio(ctx context.Context, id string) error {
	err := c.apiSend(ctx, http.MethodDelete, portfoliosPath+"/"+url.PathEscape(id), nil, nil, nil)
	if errors.Is(err, ErrNotFound) {
		return nil
	}
	return err
}
