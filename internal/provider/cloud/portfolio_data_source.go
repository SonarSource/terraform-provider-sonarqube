package cloud

import (
	"context"
	"errors"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework-validators/datasourcevalidator"
	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/datasource/schema"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/SonarSource/terraform-provider-sonarqube/internal/client"
	"github.com/SonarSource/terraform-provider-sonarqube/internal/provider/configure"
)

var (
	_ datasource.DataSource                     = &portfolioDataSource{}
	_ datasource.DataSourceWithConfigure        = &portfolioDataSource{}
	_ datasource.DataSourceWithConfigValidators = &portfolioDataSource{}
)

// NewPortfolioDataSource returns the sonarqube_cloud_portfolio data source.
func NewPortfolioDataSource() datasource.DataSource {
	return &portfolioDataSource{}
}

// portfolioDataSource uses the model of the resource: it has the same
// attributes.
type portfolioDataSource struct{ portfolioMapper }

func (d *portfolioDataSource) Metadata(_ context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_cloud_portfolio"
}

func (d *portfolioDataSource) Schema(_ context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	nonEmpty := []validator.String{stringvalidator.LengthAtLeast(1)}
	subPortfolio := portfolioSelectionDataSourceAttributes()
	subPortfolio["id"] = schema.StringAttribute{Computed: true, MarkdownDescription: "UUID of the sub-portfolio."}
	subPortfolio["parent"] = schema.StringAttribute{Computed: true,
		MarkdownDescription: "UUID of the parent sub-portfolio, which is also its key in this map, or null under the root portfolio."}
	subPortfolio["name"] = schema.StringAttribute{Computed: true, MarkdownDescription: "Name of the sub-portfolio."}
	subPortfolio["description"] = schema.StringAttribute{Computed: true, MarkdownDescription: "Description of the sub-portfolio."}
	attributes := portfolioSelectionDataSourceAttributes()
	attributes["id"] = schema.StringAttribute{Optional: true, Computed: true, Validators: nonEmpty,
		MarkdownDescription: "UUID of the portfolio to read. Set `id`, or `enterprise_id` and `name`."}
	attributes["enterprise_id"] = schema.StringAttribute{Optional: true, Computed: true,
		Validators:          append(nonEmpty, stringvalidator.ConflictsWith(path.MatchRoot("id"))),
		MarkdownDescription: "UUID of the enterprise in which to find the portfolio by `name`."}
	attributes["name"] = schema.StringAttribute{Optional: true, Computed: true,
		Validators:          append(nonEmpty, stringvalidator.AlsoRequires(path.MatchRoot("enterprise_id"))),
		MarkdownDescription: "Name of the portfolio to read. Exactly one root portfolio of the enterprise must have this name."}
	attributes["description"] = schema.StringAttribute{Computed: true, MarkdownDescription: "Description of the portfolio."}
	attributes["sub_portfolios"] = schema.MapNestedAttribute{Computed: true,
		MarkdownDescription: "The sub-portfolios at all depths, by sub-portfolio UUID.",
		NestedObject:        schema.NestedAttributeObject{Attributes: subPortfolio}}
	resp.Schema = schema.Schema{
		MarkdownDescription: "Reads one root portfolio of a SonarQube Cloud enterprise, by its UUID or by its name. " +
			"The provider must use a user token. Scoped organization tokens are not supported. `projects` does not " +
			"show the projects that the token user cannot browse, and the read gives a warning for them.",
		Attributes: attributes,
	}
}

// portfolioSelectionDataSourceAttributes are the computed attributes of
// portfolioSelectionModel.
func portfolioSelectionDataSourceAttributes() map[string]schema.Attribute {
	return map[string]schema.Attribute{
		"projects": schema.SetNestedAttribute{Computed: true,
			MarkdownDescription: "The selected project branches, or null for another selection mode.",
			NestedObject: schema.NestedAttributeObject{Attributes: map[string]schema.Attribute{
				"key":    schema.StringAttribute{Computed: true, MarkdownDescription: "Key of the project."},
				"branch": schema.StringAttribute{Computed: true, MarkdownDescription: "Name of the branch, or null for the main branch."},
			}}},
		"tags": schema.SetAttribute{Computed: true, ElementType: types.StringType,
			MarkdownDescription: "The project tags that select the projects, or null for another selection mode."},
		"organizations": schema.SetAttribute{Computed: true, ElementType: types.StringType,
			MarkdownDescription: "Keys of the organizations that select the projects, or null for another selection mode."},
		"regular_expression": schema.StringAttribute{Computed: true,
			MarkdownDescription: "The regular expression that selects the projects, or null for another selection mode."},
		"branch": schema.StringAttribute{Computed: true,
			MarkdownDescription: "The branch of an automatic selection mode, or null for the main branches."},
	}
}

func (d *portfolioDataSource) ConfigValidators(context.Context) []datasource.ConfigValidator {
	return []datasource.ConfigValidator{datasourcevalidator.ExactlyOneOf(path.MatchRoot("id"), path.MatchRoot("name"))}
}

func (d *portfolioDataSource) Configure(_ context.Context, req datasource.ConfigureRequest, resp *datasource.ConfigureResponse) {
	c, diagnostics := configure.CloudClient(req.ProviderData, "The sonarqube_cloud_portfolio data source reads a portfolio of an enterprise")
	resp.Diagnostics.Append(diagnostics...)
	d.client = c
}

func (d *portfolioDataSource) Read(ctx context.Context, req datasource.ReadRequest, resp *datasource.ReadResponse) {
	var config portfolioModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	if resp.Diagnostics.HasError() {
		return
	}
	var portfolio *client.Portfolio
	if config.ID.IsNull() {
		portfolio = d.findByName(ctx, config.EnterpriseID.ValueString(), config.Name.ValueString(), &resp.Diagnostics)
	} else {
		portfolio = d.rootPortfolio(ctx, config.ID.ValueString(), onlyRootPortfolios, &resp.Diagnostics)
	}
	if resp.Diagnostics.HasError() {
		return
	}
	tree, err := d.readTree(ctx, portfolio.ID)
	if err != nil && !errors.Is(err, errNoHierarchy) {
		resp.Diagnostics.AddError(cannotReadSubPortfolios+portfolio.ID, err.Error()+userTokenHint)
		return
	}
	// An empty prior map keys all the sub-portfolios by ID.
	d.setFrom(ctx, &config, tree, portfolioModel{SubPortfolios: types.MapValueMust(subPortfolioType, nil)}, &resp.Diagnostics)
	if resp.Diagnostics.HasError() {
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &config)...)
}

// findByName returns the one root portfolio of the enterprise that has the
// name. Names are not unique, so the provider reads the whole list, which has
// only root portfolios, and compares the names.
func (d *portfolioDataSource) findByName(ctx context.Context, enterpriseID, name string, diagnostics *diag.Diagnostics) *client.Portfolio {
	portfolios, err := d.client.ListPortfolios(ctx, enterpriseID)
	if err != nil {
		diagnostics.AddError("Cannot list the portfolios of the enterprise "+enterpriseID, err.Error()+userTokenHint)
		return nil
	}
	var found []client.Portfolio
	for _, portfolio := range portfolios {
		if portfolio.Name == name {
			found = append(found, portfolio)
		}
	}
	switch len(found) {
	case 1:
		return &found[0]
	case 0:
		diagnostics.AddAttributeError(path.Root("name"), notFound("Portfolio "+name),
			"No root portfolio of the enterprise "+enterpriseID+" has this name. Names are case-sensitive. "+
				"Check that the token user can read the portfolio."+userTokenHint)
	default:
		ids := make([]string, len(found))
		for i, portfolio := range found {
			ids[i] = portfolio.ID
		}
		diagnostics.AddAttributeError(path.Root("name"), "More than one portfolio is named "+name,
			"These root portfolios of the enterprise have this name: "+strings.Join(ids, ", ")+". Set id instead of name.")
	}
	return nil
}
