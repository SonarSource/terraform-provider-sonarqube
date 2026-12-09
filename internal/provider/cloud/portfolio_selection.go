package cloud

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/SonarSource/terraform-provider-sonarqube/internal/client"
)

// This file maps the selection attributes of sonarqube_cloud_portfolio and of
// its sub-portfolios to the API and back. The API names projects by branch ID and organizations by
// UUIDv4, and the configuration names them by key.

// notFound gives the summary of a diagnostic for an object that is not found.
func notFound(object string) string { return object + " not found" }

// portfolioMapper holds the lookups that the portfolio resource and the
// portfolio data source share.
type portfolioMapper struct{ client *client.Client }

// onlyRootPortfolios is the reason of the resource and the data source: the
// hierarchy of the root portfolio manages its sub-portfolios.
const onlyRootPortfolios = "Only root portfolios are supported."

// rootPortfolio reads a root portfolio by its UUID, or returns nil after an
// error. It refuses a sub-portfolio, and reason tells why.
func (m portfolioMapper) rootPortfolio(ctx context.Context, id, reason string, diagnostics *diag.Diagnostics) *client.Portfolio {
	portfolio, err := m.client.GetPortfolio(ctx, id)
	// The API answers 400 for an ID that is not a UUID, and 404 for an unknown
	// portfolio or one that the token user cannot read.
	if client.IsStatus(err, http.StatusBadRequest) {
		diagnostics.AddError("Invalid portfolio ID "+id, "The ID of a portfolio is a UUID.")
		return nil
	}
	if errors.Is(err, client.ErrNotFound) {
		diagnostics.AddError(notFound("Portfolio "+id),
			"No portfolio has this ID, or the token user cannot read it."+userTokenHint)
		return nil
	}
	if err != nil {
		diagnostics.AddError(cannotReadPortfolio+id, err.Error()+userTokenHint)
		return nil
	}
	if portfolio.ParentPortfolioID != nil && *portfolio.ParentPortfolioID != "" {
		diagnostics.AddError("Portfolio "+id+" is not a root portfolio",
			reason+" Use the root portfolio "+portfolio.RootPortfolioID+" instead.")
		return nil
	}
	return portfolio
}

// selectionOf returns the mode of a plan. validateSelection permits at most one
// mode attribute.
func selectionOf(model portfolioSelectionModel) string {
	switch {
	case !model.Projects.IsNull():
		return client.PortfolioSelectionProjects
	case !model.Tags.IsNull():
		return client.PortfolioSelectionTags
	case !model.Organizations.IsNull():
		return client.PortfolioSelectionOrganizations
	case !model.RegularExpression.IsNull():
		return client.PortfolioSelectionRegex
	}
	return client.PortfolioSelectionNone
}

// definition turns the plan of the portfolio or the sub-portfolio at the path
// into what the API writes. The API drops an unknown branch or organization
// and accepts a short-lived branch, so the lookups refuse them first.
func (m portfolioMapper) definition(ctx context.Context, enterpriseID string, name, description types.String,
	s portfolioSelectionModel, at path.Path, diagnostics *diag.Diagnostics) client.PortfolioDefinition {
	definition := client.PortfolioDefinition{
		Name:              name.ValueString(),
		Description:       description.ValueString(),
		Selection:         selectionOf(s),
		RegularExpression: s.RegularExpression.ValueString(),
		Branch:            s.Branch.ValueString(),
	}
	switch definition.Selection {
	case client.PortfolioSelectionProjects:
		definition.BranchIDs = m.branchIDs(ctx, s.Projects, at.AtName("projects"), diagnostics)
	case client.PortfolioSelectionTags:
		diagnostics.Append(s.Tags.ElementsAs(ctx, &definition.Tags, false)...)
	case client.PortfolioSelectionOrganizations:
		definition.OrganizationIDs = m.organizationIDs(ctx, enterpriseID, s.Organizations, at.AtName("organizations"), diagnostics)
	}
	return definition
}

// setFrom writes the portfolio into the model. prior is the state: its
// branch names keep a main branch that the configuration names, and its
// sub_portfolios keys keep the keys of the sub-portfolios. A null
// sub_portfolios stays null. SonarQube Cloud removes a deleted project or
// branch from the portfolio, so the plan shows the change.
func (m portfolioMapper) setFrom(ctx context.Context, model *portfolioModel, portfolio *client.Portfolio,
	prior portfolioModel, diagnostics *diag.Diagnostics) {
	model.ID = types.StringValue(portfolio.ID)
	model.EnterpriseID = types.StringValue(portfolio.EnterpriseID)
	model.Name = types.StringValue(portfolio.Name)
	model.Description = types.StringValue(portfolio.Description)
	m.setSelection(ctx, &model.portfolioSelectionModel, portfolio, prior.portfolioSelectionModel, diagnostics)
	model.SubPortfolios = types.MapNull(subPortfolioType)
	if !prior.SubPortfolios.IsNull() {
		model.SubPortfolios = m.subPortfolios(ctx, portfolio.Children, prior.SubPortfolios, diagnostics)
	}
}

// setSelection writes the selection of the portfolio into the model.
func (m portfolioMapper) setSelection(ctx context.Context, model *portfolioSelectionModel, portfolio *client.Portfolio,
	prior portfolioSelectionModel, diagnostics *diag.Diagnostics) {
	*model = portfolioSelectionModel{
		Projects: types.SetNull(portfolioProjectType), Tags: types.SetNull(types.StringType),
		Organizations: types.SetNull(types.StringType), RegularExpression: types.StringNull(), Branch: types.StringNull(),
	}
	switch portfolio.Selection {
	case client.PortfolioSelectionProjects:
		model.Projects = m.projectEntries(ctx, portfolio.Projects, projectBranches(ctx, prior.Projects, diagnostics), diagnostics)
	case client.PortfolioSelectionTags:
		model.Tags = stringSet(ctx, portfolio.Tags, diagnostics)
	case client.PortfolioSelectionOrganizations:
		model.Organizations = stringSet(ctx, m.organizationKeys(ctx, portfolio.OrganizationIDs, diagnostics), diagnostics)
	case client.PortfolioSelectionRegex:
		model.RegularExpression = types.StringValue(portfolio.RegularExpression)
	case client.PortfolioSelectionNone:
	default:
		diagnostics.AddError("Unknown portfolio selection", "The portfolio "+portfolio.ID+" has the selection "+
			portfolio.Selection+", which this provider version does not support.")
	}
	if client.IsAutomaticSelection(portfolio.Selection) && portfolio.BranchKey != "" {
		model.Branch = types.StringValue(portfolio.BranchKey)
	}
}

// projectBranches returns the branch of each projects entry of a state.
func projectBranches(ctx context.Context, set types.Set, diagnostics *diag.Diagnostics) map[string]types.String {
	result := map[string]types.String{}
	if set.IsNull() || set.IsUnknown() {
		return result
	}
	var entries []portfolioProjectModel
	diagnostics.Append(set.ElementsAs(ctx, &entries, false)...)
	for _, entry := range entries {
		result[entry.Key.ValueString()] = entry.Branch
	}
	return result
}

func (m portfolioMapper) branchIDs(ctx context.Context, set types.Set, at path.Path, diagnostics *diag.Diagnostics) []string {
	var entries []portfolioProjectModel
	diagnostics.Append(set.ElementsAs(ctx, &entries, false)...)
	if diagnostics.HasError() {
		return nil
	}
	keys := make([]string, len(entries))
	for i, entry := range entries {
		keys[i] = entry.Key.ValueString()
	}
	found, err := m.client.FindProjectsByKey(ctx, "", keys)
	if err != nil {
		diagnostics.AddError("Cannot read the projects of the portfolio", err.Error())
		return nil
	}
	var ids []string
	for _, entry := range entries {
		key := entry.Key.ValueString()
		if !slices.ContainsFunc(found, func(p client.Project) bool { return p.Key == key }) {
			diagnostics.AddAttributeError(at, notFound("Project "+key),
				"No project with this key was found. Check the key, and check that the token user can browse the project.")
			continue
		}
		if branch, ok := m.findBranch(ctx, key, entry.Branch, at, diagnostics); ok {
			ids = append(ids, branch.ID)
		}
	}
	return ids
}

// findBranch finds the branch of a projects entry: the main branch when the
// name is null.
func (m portfolioMapper) findBranch(ctx context.Context, key string, name types.String, at path.Path,
	diagnostics *diag.Diagnostics) (client.ProjectBranch, bool) {
	branches, ok := m.listBranches(ctx, key, diagnostics)
	if !ok {
		return client.ProjectBranch{}, false
	}
	i := slices.IndexFunc(branches, func(b client.ProjectBranch) bool {
		if name.IsNull() {
			return b.IsMain
		}
		return b.Name == name.ValueString()
	})
	switch {
	case i < 0 && name.IsNull():
		diagnostics.AddAttributeError(at, "Project "+key+" has no main branch",
			"The branch list of the project has no main branch.")
	case i < 0:
		diagnostics.AddAttributeError(at, notFound("Branch "+name.ValueString()+" of the project "+key),
			"The project has no branch with this name. Branch names are case-sensitive. An analysis of the branch makes it.")
	case branches[i].Type != client.BranchTypeLong:
		diagnostics.AddAttributeError(at, "Branch "+branches[i].Name+" of the project "+key+" is not a long-lived branch",
			"A portfolio can select only long-lived branches. The branch type is "+branches[i].Type+".")
	default:
		return branches[i], true
	}
	return client.ProjectBranch{}, false
}

// listBranches reads the branches of a project. A project that was deleted
// since the last call has none.
func (m portfolioMapper) listBranches(ctx context.Context, key string, diagnostics *diag.Diagnostics) ([]client.ProjectBranch, bool) {
	branches, err := m.client.ListProjectBranches(ctx, key)
	if errors.Is(err, client.ErrNotFound) {
		return nil, true
	}
	if err != nil {
		diagnostics.AddError("Cannot read the branches of the project "+key, err.Error())
		return nil, false
	}
	return branches, true
}

// projectEntries finds the key and the branch name of each selected branch.
func (m portfolioMapper) projectEntries(ctx context.Context, selected []client.PortfolioProject,
	prior map[string]types.String, diagnostics *diag.Diagnostics) types.Set {
	entries := []portfolioProjectModel{}
	ids := make([]string, len(selected))
	for i, s := range selected {
		ids[i] = s.ProjectID
	}
	projects, err := m.client.FindProjectsByID(ctx, "", ids)
	if err != nil {
		diagnostics.AddError("Cannot read the projects of the portfolio", err.Error())
		return types.SetNull(portfolioProjectType)
	}
	if hidden := hiddenSelections(selected, projects); len(hidden) > 0 {
		diagnostics.AddWarning(fmt.Sprintf("The portfolio selects %d projects that the token user cannot browse", hiddenProjectCount(hidden)),
			"The projects attribute does not show these projects, so it is not the full selection. An update of the "+
				"portfolio keeps them selected. Give the token user the Browse permission on these projects to see them.")
		// The schema refuses an empty set, so a configuration can match only null.
		if len(projects) == 0 {
			return types.SetNull(portfolioProjectType)
		}
	}
	for _, project := range projects {
		branches, ok := m.listBranches(ctx, project.Key, diagnostics)
		if !ok {
			return types.SetNull(portfolioProjectType)
		}
		for _, branch := range branches {
			if slices.Contains(selected, client.PortfolioProject{ProjectID: project.ID, BranchID: branch.ID}) {
				entries = append(entries, portfolioProjectModel{Key: types.StringValue(project.Key), Branch: branchValue(branch, prior[project.Key])})
			}
		}
	}
	set, d := types.SetValueFrom(ctx, portfolioProjectType, entries)
	diagnostics.Append(d...)
	return set
}

// hiddenSelections returns the selected branches of the projects that the
// project lookup did not find: the token user cannot browse them.
func hiddenSelections(selected []client.PortfolioProject, found []client.Project) []client.PortfolioProject {
	return slices.DeleteFunc(slices.Clone(selected), func(s client.PortfolioProject) bool {
		return slices.ContainsFunc(found, func(p client.Project) bool { return p.ID == s.ProjectID })
	})
}

func hiddenProjectCount(hidden []client.PortfolioProject) int {
	projects := map[string]bool{}
	for _, s := range hidden {
		projects[s.ProjectID] = true
	}
	return len(projects)
}

// hiddenBranchIDs returns the selected branches of the projects of the
// portfolio that the token user cannot browse, so that an update keeps them.
func (r *portfolioResource) hiddenBranchIDs(ctx context.Context, portfolio *client.Portfolio) ([]string, error) {
	if portfolio.Selection != client.PortfolioSelectionProjects || len(portfolio.Projects) == 0 {
		return nil, nil
	}
	ids := make([]string, len(portfolio.Projects))
	for i, s := range portfolio.Projects {
		ids[i] = s.ProjectID
	}
	found, err := r.client.FindProjectsByID(ctx, "", ids)
	if err != nil {
		return nil, err
	}
	var branchIDs []string
	for _, s := range hiddenSelections(portfolio.Projects, found) {
		branchIDs = append(branchIDs, s.BranchID)
	}
	return branchIDs, nil
}

// branchValue is null for the main branch, unless the configuration names
// it, and the name for other branches.
func branchValue(branch client.ProjectBranch, prior types.String) types.String {
	if branch.IsMain && prior.ValueString() != branch.Name {
		return types.StringNull()
	}
	return types.StringValue(branch.Name)
}

// organizationIDs finds the UUIDv4 of each organization, and refuses one that
// is not in the enterprise.
func (m portfolioMapper) organizationIDs(ctx context.Context, enterpriseID string, set types.Set, at path.Path,
	diagnostics *diag.Diagnostics) []string {
	var keys []string
	diagnostics.Append(set.ElementsAs(ctx, &keys, false)...)
	if diagnostics.HasError() {
		return nil
	}
	relations, err := m.client.ListEnterpriseOrganizationsOfEnterprise(ctx, enterpriseID)
	if err != nil {
		diagnostics.AddError("Cannot read the organizations of the enterprise "+enterpriseID, err.Error()+userTokenHint)
		return nil
	}
	var ids []string
	for _, key := range keys {
		org, ok := lookupOrganization(ctx, m.client, key, at, diagnostics)
		if !ok {
			continue
		}
		if !slices.ContainsFunc(relations, func(relation client.EnterpriseOrganization) bool { return relation.Matches(org) }) {
			diagnostics.AddAttributeError(at, "Organization "+key+" is not in the enterprise",
				"A portfolio can select only organizations of its enterprise. Attach the organization with "+
					"sonarqube_cloud_enterprise_organization first.")
			continue
		}
		ids = append(ids, org.UUIDV4)
	}
	return ids
}

// organizationKeys finds the key of each organization. An organization that
// was deleted is left out.
func (m portfolioMapper) organizationKeys(ctx context.Context, ids []string, diagnostics *diag.Diagnostics) []string {
	if len(ids) == 0 {
		return nil
	}
	organizations, err := m.client.FindOrganizationsByUUID(ctx, ids)
	if err != nil {
		diagnostics.AddError("Cannot read the organizations of the portfolio", err.Error())
		return nil
	}
	var keys []string
	for _, org := range organizations {
		if slices.Contains(ids, org.UUIDV4) {
			keys = append(keys, org.Key)
		}
	}
	return keys
}

// stringSet is an empty set, not a null one, for an empty list: the mode has
// no values, and the plan shows that.
func stringSet(ctx context.Context, values []string, diagnostics *diag.Diagnostics) types.Set {
	set, d := types.SetValueFrom(ctx, types.StringType, append([]string{}, values...))
	diagnostics.Append(d...)
	return set
}
