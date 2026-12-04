package provider

import (
	"context"
	"reflect"
	"runtime"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/resource"
)

// typeKey tells a resource from a data source of the same type name.
type typeKey struct {
	name       string
	dataSource bool
}

func (k typeKey) String() string {
	if k.dataSource {
		return "data source " + k.name
	}
	return "resource " + k.name
}

// registeredType is a resource or a data source that the provider registers.
type registeredType struct {
	typeKey
	// pkg and constructor name the function that the provider registers, such
	// as "cloud" and "NewOrganizationResource". file is the base name of the
	// file that declares it.
	pkg, constructor, file string
	// resourceValue or dataSourceValue is what the constructor returns.
	resourceValue   resource.Resource
	dataSourceValue datasource.DataSource
}

// value gives the resource or the data source.
func (r registeredType) value() any {
	if r.dataSource {
		return r.dataSourceValue
	}
	return r.resourceValue
}

// kind gives "Resource" or "DataSource", as in the Go names of the type.
func (r registeredType) kind() string {
	if r.dataSource {
		return "DataSource"
	}
	return "Resource"
}

// registeredTypes gives each resource and data source of the provider, each
// one made new for the caller.
func registeredTypes(t *testing.T) []registeredType {
	t.Helper()

	ctx := context.Background()
	p := New("test")()
	var types []registeredType
	for _, factory := range p.Resources(ctx) {
		r := factory()
		metadata := &resource.MetadataResponse{}
		r.Metadata(ctx, resource.MetadataRequest{ProviderTypeName: "sonarqube"}, metadata)
		registered := newRegisteredType(typeKey{metadata.TypeName, false}, factory)
		registered.resourceValue = r
		types = append(types, registered)
	}
	for _, factory := range p.DataSources(ctx) {
		d := factory()
		metadata := &datasource.MetadataResponse{}
		d.Metadata(ctx, datasource.MetadataRequest{ProviderTypeName: "sonarqube"}, metadata)
		registered := newRegisteredType(typeKey{metadata.TypeName, true}, factory)
		registered.dataSourceValue = d
		types = append(types, registered)
	}
	if len(types) == 0 {
		t.Fatal("the provider registers no resource and no data source")
	}
	for _, r := range types {
		// A closure has a name such as "provider.New.func1".
		if strings.Contains(r.constructor, ".") {
			t.Fatalf("%v is registered by %s.%s. Register the constructor itself, not a function that calls it.", r.typeKey, r.pkg, r.constructor)
		}
	}
	return types
}

func newRegisteredType(key typeKey, factory any) registeredType {
	fn := runtime.FuncForPC(reflect.ValueOf(factory).Pointer())
	file, _ := fn.FileLine(fn.Entry())
	// A name such as ".../internal/provider/cloud.NewOrganizationResource".
	name := fn.Name()[strings.LastIndex(fn.Name(), "/")+1:]
	pkg, constructor, _ := strings.Cut(name, ".")
	return registeredType{
		typeKey:     key,
		pkg:         pkg,
		constructor: constructor,
		file:        file[strings.LastIndex(file, "/")+1:],
	}
}
