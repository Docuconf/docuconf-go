package varlock

import (
	"encoding/json"
	"fmt"
	"reflect"
	"strings"
	"testing"
)

// one converts one item, written as the plugin writes it, beside FLAG (a
// boolean), MODE (an enum) and TOKEN (sensitive).
func one(t *testing.T, item string) (v map[string]any, warnings []string, err error) {
	t.Helper()
	f, perr := ParseFacts([]byte(`{"currentEnv": "MODE", "items": [
		{"key": "FLAG", "description": "A switch", "type": {"name": "boolean"}},
		{"key": "MODE", "description": "A mode", "type": {"name": "enum", "args": ["dev", "prod"]}},
		{"key": "TOKEN", "description": "A token", "type": {"name": "string"}, "sensitive": true},
		{"key": "X", "description": "An input", ` + item + `}]}`))
	if perr != nil {
		t.Fatal(perr)
	}
	doc, warnings, err := Contract(f, Meta{Name: "svc", Version: "1"})
	if err != nil {
		return nil, warnings, err
	}
	b, _ := json.Marshal(doc["vars"].(map[string]any)["X"])
	_ = json.Unmarshal(b, &v)
	delete(v, "description")
	return v, warnings, nil
}

func TestContract(t *testing.T) {
	for _, c := range []struct{ name, item, want, warning string }{
		{"required", `"type": {"name": "string"}, "required": true`, `{"type": "string", "required": true, "minLength": 1}`, ""},
		{"required with a value is a default", `"type": {"name": "port"}, "required": true, "value": {"value": 80}`, `{"type": "int", "min": 0, "max": 65535, "default": 80}`, ""},
		{"zero and false are values", `"type": {"name": "boolean"}, "required": true, "value": {"value": false}`, `{"type": "bool", "default": false}`, ""},
		{"a computed value", `"type": {"name": "string"}, "required": true, "value": {"fn": "op"}`, "{\"type\": \"string\", \"details\": \"When the platform does not set it, Varlock resolves it at boot with `op()`.\"}", ""},
		{"a sensitive value", `"type": {"name": "string"}, "sensitive": true, "value": {"hidden": true}`, `{"type": "string", "secret": true}`, "X: is sensitive"},
		{"int", `"type": {"name": "number", "args": [{"isInt": true, "min": 0.5, "max": 9.5}]}`, `{"type": "int", "min": 1, "max": 9}`, ""},
		{"float", `"type": {"name": "number", "args": [{"min": 0.5}]}`, `{"type": "float", "min": 0.5}`, ""},
		{"clamped", `"type": {"name": "number", "args": [{"min": 1, "coerceToMinMaxRange": true}]}`, `{"type": "float"}`, ""},
		{"divisible", `"type": {"name": "number", "args": [{"isDivisibleBy": 5}]}`, `{"type": "float"}`, "X: isDivisibleBy: a contract cannot say this"},
		{"length", `"type": {"name": "string", "args": [{"isLength": 4}]}`, `{"type": "string", "minLength": 4, "maxLength": 4}`, ""},
		{"prefix", `"type": {"name": "string", "args": [{"startsWith": "a.b"}]}`, `{"type": "string", "pattern": "^a\\.b"}`, ""},
		{"regex", `"type": {"name": "string", "args": [{"matches": {"regex": "^a$", "flags": "gi"}}]}`, `{"type": "string", "pattern": "(?i)^a$"}`, ""},
		{"regex literal", `"type": {"name": "string", "args": [{"matches": "/^a$/i"}]}`, `{"type": "string", "pattern": "(?i)^a$"}`, ""},
		{"case changed before the match", `"type": {"name": "string", "args": [{"toUpperCase": true, "matches": {"regex": "^A$", "flags": ""}}]}`, `{"type": "string", "pattern": "(?i)^A$"}`, ""},
		{"two patterns", `"type": {"name": "string", "args": [{"startsWith": "a", "endsWith": "b"}]}`, `{"type": "string", "pattern": "^a"}`, "X: endsWith: the contract has room for one pattern"},
		{"url", `"type": {"name": "url", "args": [{"allowedProtocols": ["Postgres:"], "allowedDomains": ["db"]}]}`, `{"type": "url", "schemes": ["postgres"]}`, "X: allowedDomains"},
		{"any url", `"type": {"name": "url", "args": [{"allowedProtocols": "*"}]}`, `{"type": "url"}`, ""},
		{"enum", `"type": {"name": "enum", "args": [1, 2]}, "value": {"value": 2}`, `{"type": "enum", "values": ["1", "2"], "default": "2"}`, ""},
		{"duration", `"type": {"name": "duration", "args": [{"output": "seconds", "min": "1s", "max": "1.5h"}]}, "value": {"value": "30s"}`, `{"type": "int", "min": 1000, "max": 5400000, "default": 30000}`, ""},
		{"list", `"type": {"name": "array", "args": [{"separator": ";", "element": {"name": "port", "args": [{"min": 1024}]}}]}, "value": {"value": "2000; 3000"}`, `{"type": "list", "items": "int", "encoding": "csv", "separator": ";", "minItems": 1, "itemMin": 1024, "itemMax": 65535, "default": [2000, 3000]}`, ""},
		{"json list", `"type": {"name": "array", "args": [{"format": "json", "minLength": 0, "element": {"name": "string", "args": [{"maxLength": 3}]}}]}`, `{"type": "list", "items": "string", "encoding": "json", "minItems": 0, "itemMaxLength": 3}`, ""},
		{"record", `"type": {"name": "record", "args": [{"values": {"name": "string", "args": []}}]}, "value": {"value": {"a": 1}}`, `{"type": "json", "schema": {"type": "object", "additionalProperties": {"type": "string"}}, "default": {"a": "1"}}`, ""},
		{"record of urls", `"type": {"name": "record", "args": [{"values": {"name": "url", "args": []}}]}`, `{"type": "json", "schema": {"type": "object", "additionalProperties": {"type": "string"}}}`, "X: the contract checks only the JSON type"},
		{"record size", `"type": {"name": "record", "args": [{"entriesMaxLength": 3}]}`, `{"type": "json", "schema": {"type": "object"}}`, "X: entriesMaxLength: a contract cannot say this"},
		{"plugin type", `"type": {"name": "stripeKey", "args": []}`, `{"type": "string"}`, "X: the type stripeKey comes from a plugin"},
		{"computed type", `"type": {"name": "string"}, "dynamicType": true`, `{"type": "string"}`, "X: part of its @type is computed"},

		{"if equal", `"type": {"name": "string"}, "requiredIf": {"fn": "eq", "args": [{"fn": "ref", "args": [{"value": "MODE"}]}, {"value": "prod"}]}`, `{"type": "string", "requiredIf": {"MODE": "prod"}}`, ""},
		{"if equal, reversed", `"type": {"name": "string"}, "requiredIf": {"fn": "eq", "args": [{"value": false}, {"fn": "ref", "args": [{"value": "FLAG"}]}]}`, `{"type": "string", "requiredIf": {"FLAG": false}}`, ""},
		{"if set", `"type": {"name": "string"}, "requiredIf": {"fn": "ref", "args": [{"value": "FLAG"}]}`, `{"type": "string", "requiredIf": {"FLAG": true}}`, ""},
		{"for one environment", `"type": {"name": "string"}, "requiredIf": {"fn": "forEnv", "args": [{"value": "prod"}]}`, `{"type": "string", "requiredIf": {"MODE": "prod"}}`, ""},
		{"for two environments", `"type": {"name": "string"}, "requiredIf": {"fn": "forEnv", "args": [{"value": "prod"}, {"value": "dev"}]}`, `{"type": "string"}`, "X: @required is computed"},
		{"if a value the enum lacks", `"type": {"name": "string"}, "requiredIf": {"fn": "forEnv", "args": [{"value": "staging"}]}`, `{"type": "string"}`, "X: @required is computed"},
		{"if a secret", `"type": {"name": "string"}, "requiredIf": {"fn": "eq", "args": [{"fn": "ref", "args": [{"value": "TOKEN"}]}, {"value": "a"}]}`, `{"type": "string"}`, "X: @required is computed"},
		{"conditional with a value", `"type": {"name": "string"}, "value": {"value": "a"}, "requiredIf": {"fn": "ref", "args": [{"value": "FLAG"}]}`, `{"type": "string", "default": "a"}`, ""},

		{"deprecated", `"type": {"name": "string"}, "deprecated": true, "deprecation": "Use Y"`, `{"type": "string", "deprecated": {"message": "Use Y"}}`, ""},
		{"deprecated and required", `"type": {"name": "string"}, "deprecated": true, "required": true`, `{"type": "string", "required": true, "minLength": 1}`, "X: @deprecated is left out"},
		{"docs", `"type": {"name": "string"}, "example": "a", "links": [{"url": "https://x.dev"}, {"url": "https://y.dev", "description": "Y"}]`, `{"type": "string", "examples": ["a"], "details": "See <https://x.dev>.\n\nSee [Y](https://y.dev)."}`, ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			got, warnings, err := one(t, c.item)
			if err != nil {
				t.Fatal(err)
			}
			var want map[string]any
			if err := json.Unmarshal([]byte(c.want), &want); err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(got, want) {
				t.Errorf("want %v\ngot  %v", want, got)
			}
			all := strings.Join(warnings, "\n")
			if c.warning == "" && all != "" || !strings.Contains(all, c.warning) {
				t.Errorf("want warning %q, got %q", c.warning, all)
			}
		})
	}
}

func TestContractProblems(t *testing.T) {
	for want, item := range map[string]string{
		"unknown data type":          `"type": {"name": "string"}, "problems": ["unknown data type: strng"]`,
		"RE2":                        `"type": {"name": "string", "args": [{"matches": {"regex": "^(?!a)", "flags": ""}}]}`,
		"is not a duration":          `"type": {"name": "duration"}, "value": {"value": "1m30s"}`,
		"is not a whole number":      `"type": {"name": "port"}, "value": {"value": 80.5}`,
		"needs a description":        `"key": "SHORT", "description": "abc", "type": {"name": "duration"}`,
		"upper case letters":         `"key": "db.host", "type": {"name": "string"}`,
		"\"maybe\" is not a boolean": `"type": {"name": "boolean"}, "value": {"value": "maybe"}`,
	} {
		if _, _, err := one(t, item); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: want an error with %q, got %v", item, want, err)
		}
	}
}

func TestJavaScript(t *testing.T) {
	for p, want := range map[string]string{
		`^a\.b$`:       `regex('^a\.b$')`,
		`(?i)^it's$`:   `regex('^it\'s$', i)`,
		`^(?:a|b)$`:    `regex('^(?:a|b)$')`,
		`^\pL+$`:       "",
		`\Aabc\z`:      "",
		`^[[:alpha:]]`: "",
		`a(?i)b`:       "",
	} {
		got, ok := javaScript(p)
		if ok != (want != "") || got != want {
			t.Errorf("%s: want %q, got %q", p, want, got)
		}
	}
}

func TestSchemaWarnings(t *testing.T) {
	doc := `{"metadata": {"name": "svc"}, "files": {"tls": {}}, "vars": {
		"ITEMS": {"type": "list", "items": "string", "encoding": "indexed", "description": "Items"},
		"END":   {"type": "string", "description": "Ends in a backslash"}}}`
	schema, warnings, err := Schema([]byte(doc), map[string]string{"END": `C:\`})
	if err != nil {
		t.Fatal(err)
	}
	if s := string(schema); strings.Contains(s, "ITEMS") || !strings.HasSuffix(s, "\nEND=\n") {
		t.Errorf("schema:\n%s", s)
	}
	all := fmt.Sprint(warnings)
	for _, want := range []string{"ITEMS: is one variable per item", "END: a .env file cannot hold its default", "file inputs are not in the schema"} {
		if !strings.Contains(all, want) {
			t.Errorf("no warning %q in %s", want, all)
		}
	}
}
