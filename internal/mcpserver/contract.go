package mcpserver

import (
	"slices"
	"strings"

	"go.yaml.in/yaml/v4"

	apispec "hexletbasics/api-spec"
)

// responseSchema is the JSON Schema of an operation's 200 response body, read
// from the embedded OpenAPI document (the same one internal/permissioncatalog reads,
// ADR-0020) with every $ref inlined.
//
// A tool's output schema comes from the contract rather than from reflection on
// the Go types: ogen wraps optional fields in Opt* structs that reflection would
// render as objects with Value and Set properties, which no client could match
// to the JSON the tool really returns. Reading the document also means a tool
// cannot drift from the operation it mirrors: regenerating the contract is what
// updates the schema (ADR-0021).
func responseSchema(operationID string) (map[string]any, error) {
	var doc struct {
		Paths      map[string]map[string]yaml.Node `yaml:"paths"`
		Components struct {
			Schemas map[string]any `yaml:"schemas"`
		} `yaml:"components"`
	}

	err := yaml.Unmarshal(apispec.OpenAPI, &doc)
	if err != nil {
		return nil, errs.Wrapf(err, "parse OpenAPI")
	}

	for _, methods := range doc.Paths {
		// A map value is not addressable and Decode has a pointer receiver, so
		// each node is copied once by key rather than once per range step.
		for key := range methods {
			node := methods[key]

			var op struct {
				OperationID string `yaml:"operationId"` //nolint:tagliatelle // OpenAPI document key
				Responses   map[string]struct {
					Content map[string]struct {
						Schema any `yaml:"schema"`
					} `yaml:"content"`
				} `yaml:"responses"`
			}

			err := node.Decode(&op)
			if err != nil || op.OperationID != operationID {
				continue
			}

			body, ok := op.Responses["200"].Content["application/json"]
			if !ok || body.Schema == nil {
				return nil, errs.With("operation", operationID).Errorf("operation declares no JSON 200 response")
			}

			resolved, err := inline(body.Schema, doc.Components.Schemas, nil)
			if err != nil {
				return nil, errs.With("operation", operationID).Wrapf(err, "operation schema")
			}

			schema, _ := resolved.(map[string]any)

			return schema, nil
		}
	}

	return nil, errs.With("operation", operationID).Errorf("operation is not in the contract")
}

// inline replaces every `$ref` under node with the schema it names, and turns
// OpenAPI 3.0's `nullable: true` into the JSON Schema type list that MCP clients
// validate against. A cyclic reference is an error: a tool schema must be a
// finite document, and nothing in the catalogue is recursive.
func inline(node any, components map[string]any, stack []string) (any, error) {
	switch n := node.(type) {
	case map[string]any:
		if ref, ok := n["$ref"].(string); ok {
			name, found := strings.CutPrefix(ref, "#/components/schemas/")
			if !found {
				return nil, errs.With("ref", ref).Errorf("unsupported reference")
			}

			if slices.Contains(stack, name) {
				return nil, errs.With("schema", name).Errorf("reference cycle")
			}

			target, ok := components[name]
			if !ok {
				return nil, errs.With("schema", name).Errorf("unknown schema")
			}

			return inline(target, components, append(stack, name))
		}

		out := make(map[string]any, len(n))
		for key, v := range n {
			resolved, err := inline(v, components, stack)
			if err != nil {
				return nil, err
			}

			out[key] = resolved
		}

		if nullable, _ := out["nullable"].(bool); nullable {
			delete(out, "nullable")

			return allowNull(out), nil
		}

		delete(out, "nullable")

		return out, nil
	case []any:
		out := make([]any, len(n))
		for i, v := range n {
			resolved, err := inline(v, components, stack)
			if err != nil {
				return nil, err
			}

			out[i] = resolved
		}

		return out, nil
	default:
		return node, nil
	}
}

// allowNull makes a schema accept null, which is what OpenAPI 3.0's
// `nullable: true` means. A plain type becomes a type list, and an enum gains
// null. A schema built from other schemas (the contract writes a nullable
// reference as `allOf` with `nullable`) cannot take null by editing it, since
// every branch would still refuse it, so null becomes an alternative to it.
func allowNull(schema map[string]any) map[string]any {
	for _, combined := range []string{"allOf", keyAnyOf, "oneOf"} {
		if _, ok := schema[combined]; ok {
			return map[string]any{keyAnyOf: []any{schema, map[string]any{keyType: typeNull}}}
		}
	}

	if typ, ok := schema[keyType].(string); ok {
		schema[keyType] = []any{typ, typeNull}
	}

	if values, ok := schema[keyEnum].([]any); ok {
		schema[keyEnum] = append(values, nil)
	}

	return schema
}
