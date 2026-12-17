package client

import (
	"context"
	"errors"
	"net/url"
)

// remediationAgentPath takes the internal organization ID (Organization.ID),
// not the UUID. The settings of the agent are under codeReviewAgent.
const remediationAgentPath = "/fix-suggestions/organization-configs/"

// RemediationAgentSettings is the SonarQube Remediation Agent setup of an
// organization.
type RemediationAgentSettings struct {
	// Eligible tells if the organization may use the agent.
	Eligible bool
	// PullRequestRemediation turns on the fixes of the issues found in pull
	// requests.
	PullRequestRemediation bool
	// ManualRemediation lets users send issues to the agent from the issue
	// pages.
	ManualRemediation bool
}

// RemediationAgentChange is a partial update. A nil field is left as it is.
type RemediationAgentChange struct {
	PullRequestRemediation *bool
	ManualRemediation      *bool
}

// remediationAgentPayload is the body of a read and of a patch. A read reports
// the pull request setting as prWorkflowEnabled, and as enabled, its
// deprecated name. A patch writes it as enabled.
type remediationAgentPayload struct {
	CodeReviewAgent struct {
		OrganizationEligible  *bool `json:"organizationEligible,omitempty"`
		PrWorkflowEnabled     *bool `json:"prWorkflowEnabled,omitempty"`
		Enabled               *bool `json:"enabled,omitempty"`
		DelegateIssuesEnabled *bool `json:"delegateIssuesEnabled,omitempty"`
	} `json:"codeReviewAgent"`
}

// errNoPullRequestSetting tells that a read has no pull request setting.
// Reading it as false would show a change in each plan.
var errNoPullRequestSetting = errors.New("the answer has no pull request remediation setting " +
	"(codeReviewAgent.prWorkflowEnabled or codeReviewAgent.enabled)")

// GetOrganizationRemediationAgent reads the Remediation Agent settings of an
// organization by its internal ID.
func (c *Client) GetOrganizationRemediationAgent(ctx context.Context, organizationID string) (RemediationAgentSettings, error) {
	var result remediationAgentPayload
	if err := c.apiGet(ctx, remediationAgentPath+url.PathEscape(organizationID), nil, &result); err != nil {
		return RemediationAgentSettings{}, err
	}
	agent := result.CodeReviewAgent
	pullRequests := agent.PrWorkflowEnabled
	if pullRequests == nil {
		pullRequests = agent.Enabled
	}
	if pullRequests == nil {
		return RemediationAgentSettings{}, errNoPullRequestSetting
	}
	return RemediationAgentSettings{
		Eligible:               valueOf(agent.OrganizationEligible),
		PullRequestRemediation: *pullRequests,
		ManualRemediation:      valueOf(agent.DelegateIssuesEnabled),
	}, nil
}

// UpdateOrganizationRemediationAgent writes the fields that change carries,
// as a plain JSON partial body, and leaves the other settings alone.
func (c *Client) UpdateOrganizationRemediationAgent(ctx context.Context, organizationID string, change RemediationAgentChange) error {
	var body remediationAgentPayload
	body.CodeReviewAgent.Enabled = change.PullRequestRemediation
	body.CodeReviewAgent.DelegateIssuesEnabled = change.ManualRemediation
	return c.apiPatch(ctx, remediationAgentPath+url.PathEscape(organizationID), body, nil)
}

func valueOf(b *bool) bool {
	return b != nil && *b
}
