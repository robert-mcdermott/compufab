package mcp

import (
	"maps"
	"reflect"
	"strings"
)

// Schema describes a struct that a tool takes. Fields say what they are for in
// the tag "about", and those that may be left out have omitempty. A type that
// reads itself from JSON is text to the assistant.
func Schema(of any) any { return schema(reflect.TypeOf(of)) }

// Without is a schema that does not mention one of its fields.
func Without(schema any, field string) any {
	out := maps.Clone(schema.(object))
	fields := maps.Clone(out["properties"].(object))
	delete(fields, field)
	out["properties"] = fields
	return out
}

func schema(t reflect.Type) object {
	if reflect.PointerTo(t).Implements(reflect.TypeFor[interface{ UnmarshalJSON([]byte) error }]()) {
		return object{"type": "string"}
	}
	switch t.Kind() {
	case reflect.Pointer:
		return schema(t.Elem())
	case reflect.String:
		return object{"type": "string"}
	case reflect.Bool:
		return object{"type": "boolean"}
	case reflect.Int, reflect.Int64:
		return object{"type": "integer", "minimum": 0}
	case reflect.Float64:
		return object{"type": "number", "minimum": 0}
	case reflect.Slice:
		return object{"type": "array", "items": schema(t.Elem())}
	case reflect.Map:
		return object{"type": "object", "additionalProperties": schema(t.Elem())}
	case reflect.Struct:
		fields, required := object{}, []string{}
		for i := range t.NumField() {
			f := t.Field(i)
			name, rest, _ := strings.Cut(f.Tag.Get("json"), ",")
			s := schema(f.Type)
			if s["description"] = f.Tag.Get("about"); s["description"] == "" || name == "" {
				panic(t.String() + "." + f.Name + " lacks a tag")
			}
			fields[name] = s
			if rest != "omitempty" {
				required = append(required, name)
			}
		}
		out := object{"type": "object", "properties": fields, "additionalProperties": false}
		if len(required) > 0 {
			out["required"] = required
		}
		return out
	}
	panic("no schema for " + t.String())
}
