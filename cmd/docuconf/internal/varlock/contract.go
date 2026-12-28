package varlock

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"math/big"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"
)

// Meta is what a contract says that a schema does not.
type Meta struct {
	Name       string
	AppVersion string
	// Version is the docuconf release, recorded as the generator's.
	Version string
}

// Contract converts a schema's declarations to a contract document. The
// warnings name what the contract leaves out, which Varlock still checks at
// boot. The error lists every item that cannot be declared at all.
func Contract(f *Facts, meta Meta) (doc map[string]any, warnings []string, err error) {
	c := converter{currentEnv: f.CurrentEnv, vars: map[string]map[string]any{}}
	for _, it := range f.Items {
		c.item(it)
	}
	// Conditions name other variables, so they wait for all of them.
	for _, it := range f.Items {
		c.condition(it)
	}
	if len(f.Items) == 0 {
		c.problems = append(c.problems, "the schema declares no variables")
	}
	if len(c.problems) > 0 {
		return nil, c.warnings, errors.New(strings.Join(c.problems, "\n"))
	}
	vars := map[string]any{}
	for k, v := range c.vars {
		vars[k] = v
	}
	metadata := map[string]any{
		"name":      meta.Name,
		"generator": map[string]any{"language": "env-spec", "sdk": "docuconf-varlock", "version": meta.Version},
	}
	if meta.AppVersion != "" {
		metadata["appVersion"] = meta.AppVersion
	}
	return map[string]any{
		"apiVersion": "docuconf.dev/v1alpha1",
		"kind":       "ConfigContract",
		"metadata":   metadata,
		"vars":       vars,
	}, c.warnings, nil
}

type converter struct {
	currentEnv string
	vars       map[string]map[string]any
	warnings   []string
	problems   []string
}

func (c *converter) warn(key, format string, args ...any) {
	c.warnings = append(c.warnings, key+": "+fmt.Sprintf(format, args...))
}

func (c *converter) fail(key, format string, args ...any) {
	c.problems = append(c.problems, key+": "+fmt.Sprintf(format, args...))
}

var envNameRe = regexp.MustCompile(`^[A-Z][A-Z0-9_]*$`)

func (c *converter) item(it Item) {
	if !envNameRe.MatchString(it.Key) {
		c.fail(it.Key, "a contract's variable names are upper case letters, digits and _")
		return
	}
	for _, p := range it.Problems {
		c.fail(it.Key, "%s", p)
	}
	if len(it.Problems) > 0 {
		return
	}
	v := map[string]any{}
	c.vars[it.Key] = v

	description, details := split(it.Description)
	c.typeOf(it, v, &description)
	if n, _ := split(it.Description); utf8.RuneCountInString(n) < 5 {
		c.fail(it.Key, "needs a description of at least 5 characters: write it as a comment above the variable")
	}
	v["description"] = description

	if it.Sensitive {
		v["secret"] = true
	}
	hasValue := it.Value != nil
	switch {
	case !hasValue:
	case it.Value.Fn != "":
		// The platform may set it, and Varlock computes it otherwise.
		how := "with `" + it.Value.Fn + "()`"
		if it.Value.Fn == "arrayLiteral" || it.Value.Fn == "objectLiteral" {
			how = "from other values"
		}
		details = append(details, "When the platform does not set it, Varlock resolves it at boot "+how+".")
	case it.Value.Hidden:
		c.warn(it.Key, "is sensitive, so its value in the schema is left out and the platform can set it only from a Secret; add @sensitive=false if it is not a secret")
	default:
		def, err := defaultFor(v, it, it.Value.Value)
		if err != nil {
			c.fail(it.Key, "its value in the schema: %v", err)
			break
		}
		v["default"] = def
	}
	if it.Required && !hasValue {
		v["required"] = true
		// Varlock reads an empty variable as missing, whatever its type. For a
		// contract an empty string is a value, so a required one says it here.
		if _, ok := v["minLength"]; !ok && v["type"] == "string" {
			v["minLength"] = 1
		}
	}

	if it.Example != "" && !it.Sensitive {
		v["examples"] = []any{it.Example}
	}
	if it.Deprecated {
		message := strings.TrimSpace(it.Deprecation)
		if message == "" {
			message = "No longer used"
		}
		if v["required"] == true || (it.RequiredIf != nil && !hasValue) {
			c.warn(it.Key, "@deprecated is left out: the platform cannot stop setting a required variable")
		} else {
			v["deprecated"] = map[string]any{"message": message}
		}
	}
	for _, l := range it.Links {
		if l.Description != "" {
			details = append(details, fmt.Sprintf("See [%s](%s).", l.Description, l.URL))
		} else {
			details = append(details, "See <"+l.URL+">.")
		}
	}
	if len(details) > 0 {
		v["details"] = strings.Join(details, "\n\n")
	}
}

// split takes a comment apart as the SDKs do: its first paragraph is the
// description, and the others are details.
func split(comment string) (description string, details []string) {
	for _, p := range regexp.MustCompile(`\n[ \t]*\n`).Split(strings.TrimSpace(comment), -1) {
		if p = strings.TrimSpace(p); p == "" {
			continue
		}
		if description == "" {
			description = strings.Join(strings.Fields(p), " ")
		} else {
			details = append(details, p)
		}
	}
	return description, details
}

// withNote adds a note to a description, before its full stop.
func withNote(description, note string) string {
	if d, ok := strings.CutSuffix(description, "."); ok {
		return d + " (" + note + ")."
	}
	return description + " (" + note + ")"
}

// Options that change how Varlock reads a value and not which values it
// accepts, or that accept more than the contract does. Leaving them out
// cannot let a bad value through, so they are not worth a warning.
var harmless = map[string]bool{
	"trim": true, "toUpperCase": true, "toLowerCase": true, "allowEmpty": true, "normalize": true,
	"prependHttps": true, "allowNoHost": true, "allowWildcard": true, "allowSingleLabel": true,
	"allowIp": true, "allowIpV6": true, "coerceToMinMaxRange": true, "precision": true, "output": true,
	"elementTypeName": true, "valuesTypeName": true,
}

// settings are a type's named options. take marks one as handled; the ones
// left at the end are what the contract cannot say.
type settings struct {
	m    map[string]any
	used map[string]bool
}

func settingsOf(t Type) *settings {
	s := &settings{m: map[string]any{}, used: map[string]bool{}}
	if len(t.Args) > 0 {
		if m, ok := t.Args[0].(map[string]any); ok {
			s.m = m
		}
	}
	return s
}

func (s *settings) take(name string) any {
	s.used[name] = true
	return s.m[name]
}

func (s *settings) left() []string {
	var names []string
	for k, v := range s.m {
		if !s.used[k] && !harmless[k] && v != nil && v != false {
			names = append(names, k)
		}
	}
	slices.Sort(names)
	return names
}

func (c *converter) typeOf(it Item, v map[string]any, description *string) {
	if it.DynamicType {
		c.warn(it.Key, "part of its @type is computed, so the contract holds only the rest and Varlock checks that part at boot")
	}
	s := settingsOf(it.Type)
	number := func(from, to string) {
		if n, ok := s.take(from).(json.Number); ok {
			v[to] = n
		}
	}
	bounds := func(integer bool) {
		if s.take("coerceToMinMaxRange") == true { // out of range values are moved into it
			s.take("min")
			s.take("max")
			return
		}
		number("min", "min")
		number("max", "max")
		if integer {
			for k, up := range map[string]bool{"min": true, "max": false} {
				if n, ok := v[k].(json.Number); ok {
					v[k] = wholeNumber(n, up)
				}
			}
		}
	}

	switch it.Type.Name {
	case "string":
		v["type"] = "string"
		lengths(s, "minLength", "maxLength", "isLength", v, "minLength", "maxLength")
		c.patterns(it.Key, s, v)
	case "number":
		integer := s.take("isInt") == true || fmt.Sprint(s.m["precision"]) == "0"
		v["type"] = "float"
		if integer {
			v["type"] = "int"
		}
		bounds(integer)
	case "port":
		v["type"], v["min"], v["max"] = "int", 0, 65535
		bounds(true)
	case "boolean":
		v["type"] = "bool"
	case "url":
		v["type"] = "url"
		var schemes []any
		for _, p := range list(s.take("allowedProtocols")) {
			schemes = append(schemes, strings.TrimSuffix(strings.ToLower(text(p)), ":"))
		}
		if len(schemes) > 0 && !slices.Contains(schemes, any("*")) {
			v["schemes"] = schemes
		}
	case "enum":
		var values []any
		for _, a := range it.Type.Args {
			values = append(values, text(a))
		}
		v["type"], v["values"] = "enum", values
	case "duration":
		// Varlock reads a bare number as milliseconds and rejects 1m30s, 90
		// seconds as "90" and every other encoding a contract's duration has.
		// A whole number of milliseconds is the one form both sides read alike.
		v["type"] = "int"
		v["min"] = 0
		*description = withNote(*description, "in milliseconds")
		for _, k := range []string{"min", "max"} {
			if x := s.take(k); x != nil {
				ms, err := milliseconds(x)
				if err != nil {
					c.fail(it.Key, "%s: %v", k, err)
					continue
				}
				v[k] = ms
			}
		}
	case "array":
		c.array(it, s, v)
	case "record", "simpleObject":
		schema, unsaid := recordSchema(s)
		v["type"], v["schema"] = "json", schema
		if unsaid != "" {
			c.warn(it.Key, "%s", unsaid)
		}
	default:
		// The formats a contract has no type for are strings with, where a
		// short pattern can say it, a pattern no valid value fails. The rest
		// of the check stays with Varlock.
		v["type"] = "string"
		if p, ok := formats[it.Type.Name]; ok {
			if p != "" {
				v["pattern"] = p
			}
			if it.Type.Name == "domain" {
				c.patterns(it.Key, s, v)
			}
		} else {
			c.warn(it.Key, "the type %s comes from a plugin, so the contract declares a string", it.Type.Name)
		}
	}
	if left := s.left(); len(left) > 0 && it.Type.Name != "enum" {
		c.warn(it.Key, "%s: a contract cannot say this, so only Varlock checks it, at boot", strings.Join(left, ", "))
	}
}

var formats = map[string]string{
	"email":    `^[^\s@]+@[^\s@]+$`,
	"uuid":     `^[0-9a-fA-F]{8}(-[0-9a-fA-F]{4}){3}-[0-9a-fA-F]{12}$`,
	"md5":      `^[0-9a-fA-F]{32}$`,
	"domain":   "",
	"ip":       "",
	"semver":   "",
	"isoDate":  "",
	"timeZone": "",
}

func lengths(s *settings, min, max, exact string, v map[string]any, toMin, toMax string) {
	if n, ok := s.take(exact).(json.Number); ok {
		v[toMin], v[toMax] = n, n
	}
	if n, ok := s.take(min).(json.Number); ok {
		v[toMin] = n
	}
	if n, ok := s.take(max).(json.Number); ok {
		v[toMax] = n
	}
}

// patterns sets a string's one pattern from matches, startsWith or
// endsWith. RE2 cannot say "both", so the others are left to Varlock.
func (c *converter) patterns(key string, s *settings, v map[string]any) {
	fold := s.m["toUpperCase"] == true || s.m["toLowerCase"] == true || s.m["normalize"] == true
	var found []string
	set := func(name, pattern string) {
		if fold && !strings.HasPrefix(pattern, "(?i") {
			pattern = "(?i)" + pattern // Varlock changes the case, then matches
		}
		if len(found) == 0 {
			v["pattern"] = pattern
		}
		found = append(found, name)
	}
	if m := s.take("matches"); m != nil {
		pattern, err := re2(m)
		if err != nil {
			c.fail(key, "%v", err)
		} else {
			set("matches", pattern)
		}
	}
	if p := s.take("startsWith"); p != nil && text(p) != "" {
		set("startsWith", "^"+regexp.QuoteMeta(text(p)))
	}
	if p := s.take("endsWith"); p != nil && text(p) != "" {
		set("endsWith", regexp.QuoteMeta(text(p))+"$")
	}
	if len(found) > 1 {
		c.warn(key, "%s: the contract has room for one pattern and holds %s, so only Varlock checks the rest, at boot", strings.Join(found[1:], ", "), found[0])
	}
}

var literalRe = regexp.MustCompile(`(?s)^/(.*)/([dgimsuvy]*)$`)

// re2 converts a JavaScript pattern, or says why it cannot be one.
func re2(m any) (string, error) {
	var source, flags string
	switch m := m.(type) {
	case map[string]any:
		source, flags = text(m["regex"]), text(m["flags"])
	default:
		source = text(m)
		if lit := literalRe.FindStringSubmatch(source); lit != nil { // the older "/.../i" form
			source, flags = lit[1], lit[2]
		}
	}
	var keep string
	for _, f := range flags {
		if strings.ContainsRune("ims", f) {
			keep += string(f)
		}
	}
	pattern := source
	if keep != "" {
		pattern = "(?" + keep + ")" + source
	}
	if _, err := regexp.Compile(pattern); err != nil {
		return "", fmt.Errorf("the pattern %s cannot be in a contract, whose patterns are RE2 (no lookarounds or backreferences): %v", source, err)
	}
	return pattern, nil
}

func (c *converter) array(it Item, s *settings, v map[string]any) {
	element := typeFrom(s.take("element"))
	es := settingsOf(element)
	minItems := any(1) // Varlock rejects an empty array unless minLength=0
	if element.Name == "array" || element.Name == "record" || element.Name == "simpleObject" {
		// Varlock writes these as JSON whatever the format.
		schema := map[string]any{"type": "array", "minItems": minItems}
		lengths(s, "minLength", "maxLength", "isLength", schema, "minItems", "maxItems")
		s.take("format")
		s.take("separator")
		v["type"], v["schema"] = "json", schema
		c.warn(it.Key, "the contract does not describe the list's items, so only Varlock checks them, at boot")
		return
	}
	v["type"], v["items"] = "list", "string"
	if s.take("format") == "json" {
		v["encoding"] = "json"
		s.take("separator")
	} else {
		v["encoding"], v["separator"] = "csv", ","
		if sep, ok := s.take("separator").(string); ok && sep != "" {
			v["separator"] = sep
		}
	}
	v["minItems"] = minItems
	lengths(s, "minLength", "maxLength", "isLength", v, "minItems", "maxItems")

	known := false
	switch element.Name {
	case "string":
		known = true
		lengths(es, "minLength", "maxLength", "isLength", v, "itemMinLength", "itemMaxLength")
	case "number", "port":
		integer := element.Name == "port" || es.take("isInt") == true || fmt.Sprint(es.m["precision"]) == "0"
		if !integer {
			break
		}
		known = true
		v["items"] = "int"
		if element.Name == "port" {
			v["itemMin"], v["itemMax"] = 0, 65535
		}
		if es.take("coerceToMinMaxRange") == true {
			break
		}
		if n, ok := es.take("min").(json.Number); ok {
			v["itemMin"] = wholeNumber(n, true)
		}
		if n, ok := es.take("max").(json.Number); ok {
			v["itemMax"] = wholeNumber(n, false)
		}
	}
	if left := es.left(); !known {
		c.warn(it.Key, "a contract's lists hold strings or whole numbers, so only Varlock checks that each item is a valid %s, at boot", element.Name)
	} else if len(left) > 0 {
		c.warn(it.Key, "%s of each item: a contract cannot say this, so only Varlock checks it, at boot", strings.Join(left, ", "))
	}
}

// recordSchema is the JSON Schema of a record. unsaid says what it leaves out.
func recordSchema(s *settings) (schema map[string]any, unsaid string) {
	schema = map[string]any{"type": "object"}
	if s.take("keyType") != nil {
		unsaid = "keyType: the contract does not check the keys, so only Varlock does, at boot"
	}
	if values := s.take("values"); values != nil {
		var sub map[string]any
		switch t := typeFrom(values); t.Name {
		case "number", "port":
			sub = map[string]any{"type": "number"}
		case "boolean":
			sub = map[string]any{"type": "boolean"}
		case "string", "url", "email", "domain", "ip", "uuid", "semver", "isoDate", "md5", "timeZone":
			sub = map[string]any{"type": "string"}
		}
		if sub != nil {
			schema["additionalProperties"] = sub
		}
		if t := typeFrom(values); unsaid == "" && (sub == nil || t.Name != "string" && t.Name != "number" && t.Name != "boolean" || len(t.Args) > 0) {
			unsaid = "the contract checks only the JSON type of each value, so only Varlock checks that it is a valid " + t.Name + ", at boot"
		}
	}
	return schema, unsaid
}

func typeFrom(v any) Type {
	m, ok := v.(map[string]any)
	if !ok {
		return Type{Name: "string"}
	}
	args, _ := m["args"].([]any)
	return Type{Name: text(m["name"]), Args: args}
}

// condition sets requiredIf from a computed @required.
func (c *converter) condition(it Item) {
	v := c.vars[it.Key]
	if it.RequiredIf == nil || it.Value != nil || v == nil {
		return // a variable with a value is never missing
	}
	name, want, ok := c.equality(it.RequiredIf)
	if ok && name != it.Key {
		if other := c.vars[name]; other != nil && other["secret"] != true {
			if x, ok := comparable(other, want); ok {
				v["requiredIf"] = map[string]any{name: x}
				return
			}
		}
	}
	c.warn(it.Key, "@required is computed, and the contract can only say \"required while one variable that is not a secret has one value\", so it is optional there and Varlock checks it at boot")
}

// equality reads eq($VAR, value), $VAR and forEnv(name) as VAR = value.
func (c *converter) equality(n *Node) (name string, want any, ok bool) {
	ref := func(n Node) (string, bool) {
		if n.Fn != "ref" || len(n.Args) != 1 {
			return "", false
		}
		s, ok := n.Args[0].Value.(string)
		return s, ok
	}
	switch {
	case n.Fn == "ref":
		name, ok = ref(*n)
		return name, true, ok
	case n.Fn == "forEnv" && len(n.Args) == 1 && n.Args[0].Value != nil && c.currentEnv != "":
		return c.currentEnv, n.Args[0].Value, true
	case n.Fn == "eq" && len(n.Args) == 2:
		for i, a := range n.Args {
			if name, ok := ref(a); ok && n.Args[1-i].Value != nil {
				return name, n.Args[1-i].Value, true
			}
		}
	}
	return "", nil, false
}

// comparable converts a condition's value to the type of the variable it
// is compared with, if a contract can compare that type.
func comparable(v map[string]any, want any) (any, bool) {
	switch v["type"] {
	case "string":
		_, ok := want.(string)
		return want, ok
	case "enum":
		return text(want), slices.Contains(v["values"].([]any), any(text(want)))
	case "bool":
		b, ok := want.(bool)
		return b, ok
	case "int":
		n, ok := want.(json.Number)
		return n, ok
	}
	return nil, false
}

// defaultFor converts a value written in the schema to the contract's form.
func defaultFor(v map[string]any, it Item, x any) (any, error) {
	if it.Type.Name == "duration" {
		return milliseconds(x)
	}
	switch v["type"] {
	case "int", "float":
		n, ok := new(big.Rat).SetString(strings.TrimSpace(text(x)))
		if !ok {
			return nil, fmt.Errorf("%q is not a number", text(x))
		}
		if v["type"] == "int" {
			if !n.IsInt() {
				return nil, fmt.Errorf("%s is not a whole number", text(x))
			}
			return json.Number(n.Num().String()), nil
		}
		return json.Number(strings.TrimSpace(text(x))), nil
	case "bool":
		switch strings.ToLower(strings.TrimSpace(text(x))) {
		case "true", "t", "yes", "on", "1":
			return true, nil
		case "false", "f", "no", "off", "0":
			return false, nil
		}
		return nil, fmt.Errorf("%q is not a boolean", text(x))
	case "list":
		items, ok := x.([]any)
		if s, isText := x.(string); isText {
			s = strings.TrimSpace(s)
			if strings.HasPrefix(s, "[") {
				dec := json.NewDecoder(strings.NewReader(s))
				dec.UseNumber()
				ok = dec.Decode(&items) == nil
			} else {
				sep, _ := v["separator"].(string)
				if sep == "" {
					sep = ","
				}
				for _, p := range strings.Split(s, sep) {
					if p = strings.TrimSpace(p); p != "" {
						items = append(items, p)
					}
				}
				ok = true
			}
		}
		if !ok {
			return nil, fmt.Errorf("%q is not a list", text(x))
		}
		out := []any{}
		for _, i := range items {
			if v["items"] == "int" {
				n, err := strconv.ParseInt(text(i), 10, 64)
				if err != nil {
					return nil, fmt.Errorf("%q is not a whole number", text(i))
				}
				out = append(out, n)
			} else {
				out = append(out, text(i))
			}
		}
		return out, nil
	case "json":
		s, ok := x.(string)
		if !ok {
			// {a=1} in a record of strings is the string "1".
			if m, ok := x.(map[string]any); ok && it.Type.Name == "record" {
				schema, _ := v["schema"].(map[string]any)
				if sub, _ := schema["additionalProperties"].(map[string]any); sub["type"] == "string" {
					for k := range m {
						m[k] = text(m[k])
					}
				}
			}
			return x, nil
		}
		var parsed any
		dec := json.NewDecoder(strings.NewReader(s))
		dec.UseNumber()
		if err := dec.Decode(&parsed); err != nil {
			return nil, fmt.Errorf("it is not JSON: %v", err)
		}
		return parsed, nil
	}
	return text(x), nil
}

// text writes a scalar as Varlock does in the environment.
func text(x any) string {
	switch x := x.(type) {
	case nil:
		return ""
	case string:
		return x
	case json.Number:
		return x.String()
	}
	return fmt.Sprint(x)
}

func list(x any) []any {
	switch x := x.(type) {
	case nil:
		return nil
	case []any:
		return x
	}
	return []any{x}
}

// wholeNumber moves a fractional bound of a whole number to the nearest one
// inside the range.
func wholeNumber(n json.Number, up bool) any {
	f, err := n.Float64()
	if err != nil || f == math.Trunc(f) {
		return n
	}
	if up {
		return int64(math.Ceil(f))
	}
	return int64(math.Floor(f))
}

var durationRe = regexp.MustCompile(`^([0-9]+(?:\.[0-9]+)?)\s*([A-Za-z]*)$`)

// milliseconds parses a duration as Varlock does: one number with one unit,
// or a bare number of milliseconds, rounded to a whole one.
func milliseconds(x any) (int64, error) {
	s := strings.TrimSpace(text(x))
	m := durationRe.FindStringSubmatch(s)
	if m == nil {
		return 0, fmt.Errorf("%q is not a duration Varlock reads, such as 30s or 5m", s)
	}
	var unit float64
	switch strings.ToLower(m[2]) {
	case "", "ms", "millis", "millisecond", "milliseconds":
		unit = 1
	case "s", "sec", "secs", "second", "seconds":
		unit = 1e3
	case "m", "min", "mins", "minute", "minutes":
		unit = 6e4
	case "h", "hr", "hrs", "hour", "hours":
		unit = 3.6e6
	case "d", "day", "days":
		unit = 8.64e7
	case "w", "wk", "wks", "week", "weeks":
		unit = 6.048e8
	default:
		return 0, fmt.Errorf("%q is not a duration Varlock reads, such as 30s or 5m", s)
	}
	n, err := strconv.ParseFloat(m[1], 64)
	if err != nil {
		return 0, err
	}
	return int64(math.Round(n * unit)), nil
}
