package cloud

import (
	"context"
	"errors"
	"slices"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework-validators/mapvalidator"
	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-framework/types/basetypes"

	"github.com/SonarSource/terraform-provider-sonarqube/internal/client"
)

// This file maps the sub_portfolios map of sonarqube_cloud_portfolio to the
// tree of the hierarchy API and back. The map is flat: parent names the key of
// the parent entry, so the tree can have any depth.

type subPortfolioModel struct {
	ID          types.String `tfsdk:"id"`
	Parent      types.String `tfsdk:"parent"`
	Name        types.String `tfsdk:"name"`
	Description types.String `tfsdk:"description"`
	portfolioSelectionModel
}

var subPortfolioType = subPortfoliosAttribute().NestedObject.Type().(types.ObjectType)

func subPortfoliosAttribute() schema.MapNestedAttribute {
	attributes := portfolioSelectionAttributes()
	attributes["id"] = schema.StringAttribute{Computed: true, MarkdownDescription: "UUID of the sub-portfolio.",
		// A new key has a null ID in the state, and the plan must keep it unknown.
		PlanModifiers: []planmodifier.String{stringplanmodifier.UseNonNullStateForUnknown()}}
	attributes["parent"] = schema.StringAttribute{Optional: true, Validators: []validator.String{stringvalidator.LengthAtLeast(1)},
		MarkdownDescription: "Key of the parent entry in `sub_portfolios`. When it is not set, the parent is the root portfolio. " +
			"A change moves the sub-portfolio, and the sub-portfolio keeps its ID."}
	attributes["name"], attributes["description"] = portfolioNameAttributes()
	return schema.MapNestedAttribute{Optional: true,
		Validators: []validator.Map{mapvalidator.KeysAre(stringvalidator.LengthAtLeast(1))},
		MarkdownDescription: "The sub-portfolios at all depths, by a key that only this configuration uses. Each entry has its own " +
			"selection attributes. When it is not set, Terraform does not manage the sub-portfolios. When it is set, Terraform " +
			"deletes each sub-portfolio that it does not have, with the children of that sub-portfolio.",
		NestedObject: schema.NestedAttributeObject{Attributes: attributes}}
}

// subPortfolioEntries decodes the known entries of the map.
func subPortfolioEntries(ctx context.Context, value types.Map, diagnostics *diag.Diagnostics) map[string]subPortfolioModel {
	entries := map[string]subPortfolioModel{}
	if value.IsNull() || value.IsUnknown() {
		return entries
	}
	for key, element := range value.Elements() {
		object, ok := element.(types.Object)
		if !ok || object.IsUnknown() {
			continue
		}
		var entry subPortfolioModel
		diagnostics.Append(object.As(ctx, &entry, basetypes.ObjectAsOptions{})...)
		entries[key] = entry
	}
	return entries
}

// validateSubPortfolios checks the selection of each entry, and that the
// parents are entries of the map and make no cycle.
func validateSubPortfolios(ctx context.Context, value types.Map, diagnostics *diag.Diagnostics) {
	entries := subPortfolioEntries(ctx, value, diagnostics)
	// An unknown entry is not in entries, but a parent can name it.
	keys := value.Elements()
	for key, entry := range entries {
		at := path.Root("sub_portfolios").AtMapKey(key)
		validateSelection(ctx, entry.portfolioSelectionModel, at, diagnostics)
		if entry.Parent.IsNull() || entry.Parent.IsUnknown() {
			continue
		}
		if _, ok := keys[entry.Parent.ValueString()]; !ok {
			diagnostics.AddAttributeError(at.AtName("parent"), "Unknown parent "+entry.Parent.ValueString(),
				"parent must be a key of sub_portfolios. To put the sub-portfolio under the root portfolio, do not set parent.")
		} else if inCycle(entries, key) {
			diagnostics.AddAttributeError(at.AtName("parent"), "Sub-portfolio "+key+" is in a cycle of parents",
				"Each chain of parents must end at an entry without parent, which is under the root portfolio.")
		}
	}
}

// inCycle reports whether the chain of parents from the start key comes back
// to it. An entry whose chain only reaches a cycle is not in it.
func inCycle(entries map[string]subPortfolioModel, start string) bool {
	seen := map[string]bool{}
	for key := start; !seen[key]; {
		seen[key] = true
		entry, ok := entries[key]
		if !ok || entry.Parent.IsNull() || entry.Parent.IsUnknown() {
			return false
		}
		key = entry.Parent.ValueString()
		if key == start {
			return true
		}
	}
	return false
}

// subPortfolioKeys has the keys of a request tree, in the order of the request.
type subPortfolioKeys struct {
	key      string
	children []subPortfolioKeys
}

// subPortfolioRequest is the request tree of the sub_portfolios of a plan.
type subPortfolioRequest struct {
	entries  map[string]subPortfolioModel
	children []client.SubPortfolio
	keys     []subPortfolioKeys
}

// subPortfolioRequest builds the request tree before any write, so that a
// failed lookup changes nothing. An entry with a known ID keeps it.
func (m portfolioMapper) subPortfolioRequest(ctx context.Context, plan portfolioModel, diagnostics *diag.Diagnostics) subPortfolioRequest {
	entries := subPortfolioEntries(ctx, plan.SubPortfolios, diagnostics)
	byParent := map[string][]string{}
	for key, entry := range entries {
		byParent[entry.Parent.ValueString()] = append(byParent[entry.Parent.ValueString()], key)
	}
	added := 0
	var build func(parent string) ([]client.SubPortfolio, []subPortfolioKeys)
	build = func(parent string) ([]client.SubPortfolio, []subPortfolioKeys) {
		keys := byParent[parent]
		slices.Sort(keys)
		nodes := make([]client.SubPortfolio, len(keys))
		refs := make([]subPortfolioKeys, len(keys))
		for i, key := range keys {
			added++
			entry := entries[key]
			nodes[i] = client.SubPortfolio{ID: entry.ID.ValueString(), Definition: m.definition(ctx, plan.EnterpriseID.ValueString(),
				entry.Name, entry.Description, entry.portfolioSelectionModel, path.Root("sub_portfolios").AtMapKey(key), diagnostics)}
			refs[i].key = key
			nodes[i].Children, refs[i].children = build(key)
		}
		return nodes, refs
	}
	// The key "" is not permitted, so the null parent of the top entries is "".
	children, keys := build("")
	if added != len(entries) {
		diagnostics.AddAttributeError(path.Root("sub_portfolios"), "Sub-portfolios are not under the root portfolio",
			"The parents of some entries make a cycle.")
	}
	return subPortfolioRequest{entries: entries, children: children, keys: keys}
}

// writeHierarchy writes the root portfolio and the request tree, and sets the
// IDs of the new sub-portfolios in the plan. It returns false when the API did
// not write the tree. After a write, plan.SubPortfolios matches the server,
// also when there is an error.
func (m portfolioMapper) writeHierarchy(ctx context.Context, plan *portfolioModel, root client.PortfolioDefinition,
	request subPortfolioRequest, diagnostics *diag.Diagnostics) bool {
	id := plan.ID.ValueString()
	result, err := m.client.UpdatePortfolioHierarchy(ctx, id, plan.EnterpriseID.ValueString(), root, request.children)
	if err != nil {
		detail := err.Error()
		if isAccessDenied(err) {
			detail += userTokenHint
		} else if errors.Is(err, client.ErrNotFound) {
			detail += "\n\nThe portfolio was deleted, or " + noHierarchy
		}
		diagnostics.AddError("Cannot write the sub-portfolios of the portfolio "+id, detail)
		return false
	}
	if setIDs(request.keys, result.Children, request.entries) {
		value, d := types.MapValueFrom(ctx, subPortfolioType, request.entries)
		diagnostics.Append(d...)
		plan.SubPortfolios = value
		return true
	}
	diagnostics.AddError("Unexpected response for the sub-portfolios of the portfolio "+id,
		"The response does not have the tree of the request. Terraform saves the sub-portfolios that it reads again. "+
			"A new sub-portfolio gets its ID as key, so the next plan shows a replacement for it.")
	tree, err := m.readTree(ctx, id)
	if err != nil {
		diagnostics.AddError(cannotReadSubPortfolios+id, err.Error()+userTokenHint)
		return false
	}
	prior, d := types.MapValueFrom(ctx, subPortfolioType, request.entries)
	diagnostics.Append(d...)
	plan.SubPortfolios = m.subPortfolios(ctx, tree.Children, prior, diagnostics)
	return true
}

// noHierarchy tells why the API answers 404 for the sub-portfolios of a
// portfolio that exists.
const noHierarchy = "the enterprise does not have sub-portfolios."

// errNoHierarchy is the error of readTree for a portfolio that exists when
// the enterprise does not have sub-portfolios.
var errNoHierarchy = errors.New("the API answers 404 for the sub-portfolios of the portfolio, which exists: " + noHierarchy)

// readTree reads a root portfolio with its sub-portfolios. The tree read also
// answers 404 when the enterprise does not have sub-portfolios, so a plain
// read tells if the portfolio exists. Then readTree returns the portfolio
// without sub-portfolios and errNoHierarchy.
func (m portfolioMapper) readTree(ctx context.Context, id string) (*client.Portfolio, error) {
	tree, err := m.client.GetPortfolioTree(ctx, id)
	if !errors.Is(err, client.ErrNotFound) {
		return tree, err
	}
	portfolio, err := m.client.GetPortfolio(ctx, id)
	if err != nil {
		return nil, err
	}
	return portfolio, errNoHierarchy
}

// portfolioNames returns the names of the portfolios and of all their
// sub-portfolios.
func portfolioNames(portfolios []client.Portfolio) string {
	var names []string
	walkTree(portfolios, func(p *client.Portfolio) { names = append(names, p.Name) })
	return strings.Join(names, ", ")
}

func walkTree(portfolios []client.Portfolio, visit func(*client.Portfolio)) {
	for i := range portfolios {
		visit(&portfolios[i])
		walkTree(portfolios[i].Children, visit)
	}
}

// setIDs copies the IDs of the response into the entries. The children of
// the response have the order of the request, and the names make sure of it.
func setIDs(keys []subPortfolioKeys, children []client.Portfolio, entries map[string]subPortfolioModel) bool {
	if len(keys) != len(children) {
		return false
	}
	for i, k := range keys {
		entry := entries[k.key]
		if children[i].Name != entry.Name.ValueString() {
			return false
		}
		entry.ID = types.StringValue(children[i].ID)
		entries[k.key] = entry
		if !setIDs(k.children, children[i].Children, entries) {
			return false
		}
	}
	return true
}

// subPortfolios maps the tree of the API to the map. A sub-portfolio keeps
// the key that has its ID in prior. Another one gets its ID as key, so the
// plan shows its deletion.
func (m portfolioMapper) subPortfolios(ctx context.Context, children []client.Portfolio, prior types.Map,
	diagnostics *diag.Diagnostics) types.Map {
	priorEntries := subPortfolioEntries(ctx, prior, diagnostics)
	keyOf := map[string]string{}
	for key, entry := range priorEntries {
		if id := entry.ID.ValueString(); id != "" {
			keyOf[id] = key
		}
	}
	entries := map[string]subPortfolioModel{}
	var walk func(children []client.Portfolio, parent types.String)
	walk = func(children []client.Portfolio, parent types.String) {
		for i := range children {
			child := &children[i]
			key, ok := keyOf[child.ID]
			if !ok {
				key = child.ID
			}
			entry := subPortfolioModel{ID: types.StringValue(child.ID), Parent: parent,
				Name: types.StringValue(child.Name), Description: types.StringValue(child.Description)}
			m.setSelection(ctx, &entry.portfolioSelectionModel, child, priorEntries[key].portfolioSelectionModel, diagnostics)
			entries[key] = entry
			walk(child.Children, types.StringValue(key))
		}
	}
	walk(children, types.StringNull())
	value, d := types.MapValueFrom(ctx, subPortfolioType, entries)
	diagnostics.Append(d...)
	return value
}
