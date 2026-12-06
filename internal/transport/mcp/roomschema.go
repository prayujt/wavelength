package mcp

import "github.com/google/jsonschema-go/jsonschema"

func roomInputSchema[T any]() *jsonschema.Schema {
	schema, err := jsonschema.For[T](nil)
	if err != nil {
		panic(err) // static tool schema, not request data
	}
	schema.OneOf = []*jsonschema.Schema{{Required: []string{"device_id"}}, {Required: []string{"target"}}}
	ids := schema.Properties["target"].Properties["room_ids"]
	ids.MinItems, ids.MaxItems, ids.UniqueItems = jsonschema.Ptr(1), jsonschema.Ptr(8), true
	if operation := schema.Properties["operation"]; operation != nil {
		// Exactly one command in the structured form; a structured command
		// and old flat fields cannot describe competing operations.
		operation.MinProperties, operation.MaxProperties = jsonschema.Ptr(1), jsonschema.Ptr(1)
		operation.Properties["place"].Properties["placement"].Enum = []any{"end", "next", "replace_pending", "replace_and_play"}
		operation.Properties["repeat"].Properties["mode"].Enum = []any{"off", "one", "all"}
		operation.Properties["transport"].Properties["action"].Enum = []any{"start", "pause", "resume", "skip", "stop"}
		var legacyFields []*jsonschema.Schema
		for _, field := range []string{"action", "tracks", "item_id", "before_item_id", "repeat_mode", "position_ms"} {
			legacyFields = append(legacyFields, &jsonschema.Schema{Required: []string{field}})
		}
		schema.AllOf = []*jsonschema.Schema{{OneOf: []*jsonschema.Schema{
			{Required: []string{"action"}},
			{Required: []string{"operation"}, Not: &jsonschema.Schema{AnyOf: legacyFields}},
		}}}
	}
	return schema
}
