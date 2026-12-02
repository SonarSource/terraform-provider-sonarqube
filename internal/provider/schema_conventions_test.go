package provider

import (
	"context"
	"slices"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-go/tfprotov6"
)

// schemaAttribute is an attribute of the provider, a resource or a data
// source, at any depth.
type schemaAttribute struct {
	path string
	*tfprotov6.SchemaAttribute
	// hidden tells that a parent attribute is sensitive or write-only, so
	// that Terraform already hides this attribute.
	hidden bool
}

// schemaBlock is the schema of the provider, a resource or a data source, or
// a block in one of them.
type schemaBlock struct {
	path string
	*tfprotov6.SchemaBlock
}

// protocolSchemas gives the schema of the provider, each resource and each data
// source, as Terraform gets them. They hold the nested attributes and blocks.
func protocolSchemas(t *testing.T) map[string]*tfprotov6.Schema {
	t.Helper()

	resp, err := NewProtocol6("test")().GetProviderSchema(context.Background(), &tfprotov6.GetProviderSchemaRequest{})
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range resp.Diagnostics {
		t.Errorf("%s: %s", d.Summary, d.Detail)
	}
	// A schema error can leave the schemas out of the response.
	if len(resp.Diagnostics) > 0 || resp.Provider == nil {
		t.FailNow()
	}
	schemas := map[string]*tfprotov6.Schema{"provider": resp.Provider}
	for name, s := range resp.ResourceSchemas {
		schemas["resource "+name] = s
	}
	for name, s := range resp.DataSourceSchemas {
		schemas["data source "+name] = s
	}
	return schemas
}

// walkSchema gives each block and each attribute of s, also nested ones.
func walkSchema(owner string, s *tfprotov6.Schema) ([]schemaBlock, []schemaAttribute) {
	var blocks []schemaBlock
	var attributes []schemaAttribute
	var walkAttributes func(path string, list []*tfprotov6.SchemaAttribute, hidden bool)
	walkAttributes = func(path string, list []*tfprotov6.SchemaAttribute, hidden bool) {
		for _, a := range list {
			attributes = append(attributes, schemaAttribute{path + "." + a.Name, a, hidden})
			if a.NestedType != nil {
				walkAttributes(path+"."+a.Name, a.NestedType.Attributes, hidden || a.Sensitive || a.WriteOnly)
			}
		}
	}
	var walkBlock func(path string, b *tfprotov6.SchemaBlock)
	walkBlock = func(path string, b *tfprotov6.SchemaBlock) {
		blocks = append(blocks, schemaBlock{path, b})
		walkAttributes(path, b.Attributes, false)
		for _, nested := range b.BlockTypes {
			walkBlock(path+"."+nested.TypeName, nested.Block)
		}
	}
	walkBlock(owner, s.Block)
	return blocks, attributes
}

// Each schema, block and attribute has a description, because the Registry
// docs show it. See "Documentation" in CONTRIBUTING.md.
func TestSchemaDescriptions(t *testing.T) {
	t.Parallel()

	for owner, s := range protocolSchemas(t) {
		blocks, attributes := walkSchema(owner, s)
		for _, b := range blocks {
			if strings.TrimSpace(b.Description) == "" {
				t.Errorf("%s has no description. Set Description or MarkdownDescription in its schema.", b.path)
			}
		}
		for _, a := range attributes {
			if strings.TrimSpace(a.Description) == "" {
				t.Errorf("%s has no description. Set Description or MarkdownDescription in its schema.", a.path)
			}
		}
	}
}

// secretWords are the last words of attribute names that hold a secret.
var secretWords = []string{"token", "secret", "password", "passphrase", "license"}

func holdsSecret(name string) bool {
	words := strings.Split(name, "_")
	return slices.Contains(secretWords, words[len(words)-1]) || strings.HasSuffix(name, "private_key")
}

// An attribute that holds a secret is sensitive or write-only, so that
// Terraform does not show it. See "Implementation rules" in AGENTS.md.
func TestSecretAttributesAreSensitive(t *testing.T) {
	t.Parallel()

	for owner, s := range protocolSchemas(t) {
		_, attributes := walkSchema(owner, s)
		for _, a := range attributes {
			if holdsSecret(a.Name) && !a.Sensitive && !a.WriteOnly && !a.hidden {
				t.Errorf("%s holds a secret, but it is not sensitive. Set Sensitive: true, or WriteOnly: true.", a.path)
			}
		}
	}
}
