package main

import (
	"context"
	"fmt"
	"sort"

	"github.com/hashicorp/terraform-plugin-framework/providerserver"
	"github.com/hashicorp/terraform-plugin-go/tfprotov6"
	"github.com/hashicorp/terraform-plugin-go/tftypes"

	"github.com/JerryBalmer1/terraform-provider-docker/internal/provider"
)

// Kinds in a Doc, in report order.
var kinds = []string{"provider", "resource", "data_source", "ephemeral_resource", "action", "list_resource", "resource_identity", "function"}

// Doc is the normalized, deterministic schema of a provider build. Kinds maps a kind to type name to Schema (functions
// and identities are encoded as Schema too: see dumpFunction and dumpIdentity).
type Doc struct {
	Version string                       `json:"version"`
	Kinds   map[string]map[string]*Block `json:"kinds"`
}

// Block is a schema block: attributes and nested blocks. Every Block, nested or not, has the same shape.
type Block struct {
	Nesting    string            `json:"nesting,omitempty"`
	MinItems   int64             `json:"min_items,omitempty"`
	MaxItems   int64             `json:"max_items,omitempty"`
	Deprecated bool              `json:"deprecated,omitempty"`
	Attributes map[string]*Attr  `json:"attributes,omitempty"`
	Blocks     map[string]*Block `json:"blocks,omitempty"`
}

// Attr is one attribute. A nested attribute (framework SingleNestedAttribute and friends) has Nested instead of Type.
type Attr struct {
	Type       string `json:"type,omitempty"`
	Required   bool   `json:"required,omitempty"`
	Optional   bool   `json:"optional,omitempty"`
	Computed   bool   `json:"computed,omitempty"`
	Sensitive  bool   `json:"sensitive,omitempty"`
	WriteOnly  bool   `json:"write_only,omitempty"`
	Deprecated bool   `json:"deprecated,omitempty"`
	Nested     *Block `json:"nested,omitempty"`
}

// Dump instantiates the provider in process through its public constructor and the framework's protocol 6 server and
// returns the normalized schema. It uses only provider.New and the public protocol types, so the same source dumps any
// release of the provider.
func Dump(ctx context.Context, version string) (*Doc, error) {
	srv := providerserver.NewProtocol6(provider.New(version)())()
	resp, err := srv.GetProviderSchema(ctx, &tfprotov6.GetProviderSchemaRequest{})
	if err != nil {
		return nil, err
	}
	for _, d := range resp.Diagnostics {
		if d.Severity == tfprotov6.DiagnosticSeverityError {
			return nil, fmt.Errorf("GetProviderSchema: %s: %s", d.Summary, d.Detail)
		}
	}
	doc := &Doc{Version: version, Kinds: map[string]map[string]*Block{}}
	for _, k := range kinds {
		doc.Kinds[k] = map[string]*Block{}
	}
	doc.Kinds["provider"]["provider"] = dumpBlock(resp.Provider.Block)
	for n, s := range resp.ResourceSchemas {
		doc.Kinds["resource"][n] = dumpBlock(s.Block)
	}
	for n, s := range resp.DataSourceSchemas {
		doc.Kinds["data_source"][n] = dumpBlock(s.Block)
	}
	for n, s := range resp.EphemeralResourceSchemas {
		doc.Kinds["ephemeral_resource"][n] = dumpBlock(s.Block)
	}
	for n, s := range resp.ListResourceSchemas {
		doc.Kinds["list_resource"][n] = dumpBlock(s.Block)
	}
	for n, s := range resp.ActionSchemas {
		doc.Kinds["action"][n] = dumpBlock(s.Schema.Block)
	}
	for n, f := range resp.Functions {
		doc.Kinds["function"][n] = dumpFunction(f)
	}
	ids, err := srv.GetResourceIdentitySchemas(ctx, &tfprotov6.GetResourceIdentitySchemasRequest{})
	if err != nil {
		return nil, err
	}
	for n, s := range ids.IdentitySchemas {
		doc.Kinds["resource_identity"][n] = dumpIdentity(s)
	}
	return doc, nil
}

func typeString(t tftypes.Type) string {
	if t == nil {
		return ""
	}
	return t.String()
}

func dumpBlock(b *tfprotov6.SchemaBlock) *Block {
	out := &Block{}
	if b == nil {
		return out
	}
	out.Deprecated = b.Deprecated
	if len(b.Attributes) > 0 {
		out.Attributes = map[string]*Attr{}
	}
	for _, a := range b.Attributes {
		out.Attributes[a.Name] = dumpAttr(a)
	}
	if len(b.BlockTypes) > 0 {
		out.Blocks = map[string]*Block{}
	}
	for _, nb := range b.BlockTypes {
		c := dumpBlock(nb.Block)
		c.Nesting = nb.Nesting.String()
		c.MinItems = nb.MinItems
		c.MaxItems = nb.MaxItems
		out.Blocks[nb.TypeName] = c
	}
	return out
}

func dumpAttr(a *tfprotov6.SchemaAttribute) *Attr {
	out := &Attr{Type: typeString(a.Type), Required: a.Required, Optional: a.Optional, Computed: a.Computed,
		Sensitive: a.Sensitive, WriteOnly: a.WriteOnly, Deprecated: a.Deprecated}
	if a.NestedType != nil {
		n := &Block{Nesting: a.NestedType.Nesting.String(), Attributes: map[string]*Attr{}}
		for _, c := range a.NestedType.Attributes {
			n.Attributes[c.Name] = dumpAttr(c)
		}
		out.Nested = n
	}
	return out
}

// dumpFunction encodes a function as a Block: parameter "NN:name" (position and name, zero padded) is an attribute whose
// Type is its type, Optional when it accepts null; the variadic parameter is "variadic:name"; the return type is the
// attribute "return" (Computed). Position is part of the key: moving or inserting a parameter reads as remove + add.
func dumpFunction(f *tfprotov6.Function) *Block {
	out := &Block{Attributes: map[string]*Attr{}, Deprecated: f.DeprecationMessage != ""}
	for i, p := range f.Parameters {
		out.Attributes[fmt.Sprintf("param%02d:%s", i, p.Name)] = &Attr{Type: typeString(p.Type), Required: true}
	}
	if f.VariadicParameter != nil {
		out.Attributes["variadic:"+f.VariadicParameter.Name] = &Attr{Type: typeString(f.VariadicParameter.Type), Optional: true}
	}
	if f.Return != nil {
		out.Attributes["return"] = &Attr{Type: typeString(f.Return.Type), Computed: true}
	}
	return out
}

// dumpIdentity encodes a resource identity schema: Required when required for import, else Optional.
func dumpIdentity(s *tfprotov6.ResourceIdentitySchema) *Block {
	out := &Block{Attributes: map[string]*Attr{}}
	for _, a := range s.IdentityAttributes {
		out.Attributes[a.Name] = &Attr{Type: typeString(a.Type), Required: a.RequiredForImport, Optional: a.OptionalForImport}
	}
	return out
}

// counts returns, per kind, the number of types, for the report.
func counts(d *Doc) string {
	var parts []string
	for _, k := range kinds {
		parts = append(parts, fmt.Sprintf("%s=%d", k, len(d.Kinds[k])))
	}
	return joinSorted(parts)
}

func joinSorted(p []string) string {
	sort.Strings(p)
	s := ""
	for i, x := range p {
		if i > 0 {
			s += " "
		}
		s += x
	}
	return s
}
