package main

import (
	"encoding/json"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"

	"github.com/docuconf/docuconf-go/cmd/docuconf/internal/platform"
	"github.com/docuconf/docuconf-go/cmd/docuconf/internal/varlock"
)

const varlockExample = "../../examples/varlock"

// varlockBin returns the Varlock the tests run: testdata/varlock pins it,
// and npm ci installs it on first use. Without node and npm the tests that
// need it are skipped; TestVarlockContract and the ones in
// internal/varlock do not.
func varlockBin(t *testing.T) string {
	t.Helper()
	for _, b := range []string{"node", "npm"} {
		if _, err := exec.LookPath(b); err != nil {
			t.Skipf("%s is not installed", b)
		}
	}
	dir, err := filepath.Abs(filepath.Join("testdata", "varlock"))
	if err != nil {
		t.Fatal(err)
	}
	bin := filepath.Join(dir, "node_modules", ".bin", "varlock")
	if _, err := os.Stat(bin); err != nil {
		cmd := exec.Command("npm", "ci", "--no-audit", "--no-fund")
		cmd.Dir = dir
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("npm ci in %s: %v\n%s", dir, err, out)
		}
	}
	return bin
}

// varlockRun runs a program under varlock run with exactly env, and returns
// the environment the program saw.
func varlockRun(t *testing.T, bin, dir string, env map[string]string) (map[string]string, string, error) {
	t.Helper()
	cmd := exec.Command(bin, "run", "--path", filepath.ToSlash(dir)+"/", "--no-redact-stdout", "--", "node", "-p", "JSON.stringify(process.env)")
	cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "HOME=" + t.TempDir()}
	for k, v := range env {
		cmd.Env = append(cmd.Env, k+"="+v)
	}
	var stdout, stderr strings.Builder
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		return nil, stdout.String() + stderr.String(), err
	}
	var got map[string]string
	if err := json.Unmarshal([]byte(stdout.String()), &got); err != nil {
		t.Fatalf("%v in %q", err, stdout.String())
	}
	return got, stderr.String(), nil
}

// TestVarlockExample is the whole path: the committed contract is what the
// schema exports, the platform's values pass vet, and the app under Varlock
// accepts and reads exactly what docuconf render puts in the pod.
func TestVarlockExample(t *testing.T) {
	bin := varlockBin(t)
	contract := filepath.Join(varlockExample, "contract.cue")
	values := filepath.Join(varlockExample, "deploy", "values.yaml")
	if _, errOut, code := docuconf(t, "varlock", "export", "-varlock", bin, "-path", varlockExample, "-name", "orders-api", "-check", contract); code != 0 {
		t.Fatalf("contract.cue is out of date: exit %d\n%s", code, errOut)
	}
	if out, errOut, code := docuconf(t, "vet", "-contract", contract, "-values", values); code != 0 {
		t.Fatalf("vet: exit %d\n%s%s", code, out, errOut)
	}

	rendered, errOut, code := docuconf(t, "render", "-contract", contract, "-values", values)
	if code != 0 {
		t.Fatalf("render: exit %d\n%s", code, errOut)
	}
	var pod struct {
		Env []struct{ Name, Value string }
	}
	if err := yaml.Unmarshal([]byte(rendered), &pod); err != nil {
		t.Fatal(err)
	}
	secrets := map[string]string{"DATABASE_URL": "postgres://orders:pw@db/orders", "PAYMENTS_KEY": "sk_live_1"}
	env := map[string]string{}
	for _, e := range pod.Env {
		env[e.Name] = e.Value
		if s, ok := secrets[e.Name]; ok {
			env[e.Name] = s
		}
	}
	got, out, err := varlockRun(t, bin, varlockExample, env)
	if err != nil {
		t.Fatalf("varlock rejects what docuconf render wrote: %v\n%s", err, out)
	}
	for k, want := range env {
		if got[k] != want {
			t.Errorf("%s: the pod has %q, the app reads %q", k, want, got[k])
		}
	}
	if got["PORT"] != "8080" {
		t.Errorf("PORT: want the schema's default, got %q", got["PORT"])
	}

	// What vet rejects, Varlock rejects too.
	for k, bad := range map[string]string{"PORT": "80", "APP_ENV": "prod", "REQUEST_TIMEOUT": "30", "DATABASE_URL": "mysql://db", "RECEIPTS_FROM": ""} {
		e := maps.Clone(env)
		e[k] = bad
		if _, _, err := varlockRun(t, bin, varlockExample, e); err == nil {
			t.Errorf("varlock accepts %s=%q", k, bad)
		}
	}
}

// TestVarlockExportLeavesTheAppAlone checks that an export runs none of the
// schema's functions, does not regenerate the app's types, cleans up, and
// never prints a sensitive value.
func TestVarlockExportLeavesTheAppAlone(t *testing.T) {
	bin := varlockBin(t)
	dir := t.TempDir()
	schema := `# @defaultSensitive=false @defaultRequired=infer
# @generateTsTypes(path=env.d.ts)
# ---
# Signs session cookies
# @sensitive
SESSION_KEY=hunter2-hunter2
# Token from the vault
# @sensitive
TOKEN=exec('touch ran-the-command && echo x')
`
	if err := os.WriteFile(filepath.Join(dir, ".env.schema"), []byte(schema), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, ".env.production"), []byte("LOG_LEVEL=warn\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	out, errOut, code := docuconf(t, "varlock", "export", "-varlock", bin, "-path", dir, "-name", "svc")
	if code != 0 {
		t.Fatalf("exit %d\n%s", code, errOut)
	}
	if strings.Contains(out+errOut, "hunter2") {
		t.Errorf("a sensitive value was printed:\n%s%s", out, errOut)
	}
	for _, want := range []string{"SESSION_KEY: is sensitive", ".env.production: values set there"} {
		if !strings.Contains(errOut, want) {
			t.Errorf("no warning %q in:\n%s", want, errOut)
		}
	}
	if !strings.Contains(out, "Varlock resolves it at boot with `exec()`") {
		t.Errorf("the contract does not say TOKEN is resolved by Varlock:\n%s", out)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, e := range entries {
		names = append(names, e.Name())
	}
	if !slices.Equal(names, []string{".env.production", ".env.schema"}) {
		t.Errorf("files after the export: %v", names)
	}

	// A schema Varlock cannot read is Varlock's error, in full.
	if err := os.WriteFile(filepath.Join(dir, ".env.schema"), []byte("# A misspelled type\n# @type=strng\nA=1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, errOut, code := docuconf(t, "varlock", "export", "-varlock", bin, "-path", dir, "-name", "svc"); code != 2 || !strings.Contains(errOut, "A: unknown data type: strng") {
		t.Errorf("a bad schema: exit %d\n%s", code, errOut)
	}
}

// TestVarlockSchemaRoundTrip writes the schema of every example contract
// and exports it again: Varlock can read each one, and what both formats
// can say survives.
func TestVarlockSchemaRoundTrip(t *testing.T) {
	bin := varlockBin(t)
	contracts, _ := filepath.Glob(examples + "/*_contract.cue")
	contracts = append(contracts, "../../examples/orders/contract.cue", kitchen)
	for _, file := range contracts {
		t.Run(filepath.Base(file), func(t *testing.T) {
			args := []string{"varlock", "schema", "-contract", file}
			schema, errOut, code := docuconf(t, args...)
			if code != 0 && strings.Contains(errOut, "declares roles") {
				schema, errOut, code = docuconf(t, append(args, "-role", "web")...)
			}
			if code != 0 {
				t.Fatalf("schema: exit %d\n%s", code, errOut)
			}
			dir := t.TempDir()
			if err := os.WriteFile(filepath.Join(dir, ".env.schema"), []byte(schema), 0o644); err != nil {
				t.Fatal(err)
			}
			back := filepath.Join(dir, "contract.cue")
			if _, errOut, code := docuconf(t, "varlock", "export", "-varlock", bin, "-path", dir, "-name", "svc", "-o", back); code != 0 {
				t.Fatalf("export: exit %d\n%s\n%s", code, errOut, schema)
			}
			before, after := contractVars(t, file), contractVars(t, back)
			for name, a := range after {
				if name == "DOCUCONF_ROLE" {
					continue // -role leaves it one value
				}
				b := before[name]
				if b == nil {
					t.Errorf("%s appeared", name)
					continue
				}
				keys := []string{"required", "requiredIf", "secret"}
				if a["type"] == b["type"] {
					keys = append(keys, "type", "min", "max", "values", "schemes", "maxLength", "items", "maxItems", "itemMin", "itemMax", "itemMinLength", "itemMaxLength", "default")
				} else if !slices.Contains([]any{"duration", "keySet", "json"}, b["type"]) {
					t.Errorf("%s: %v became %v", name, b["type"], a["type"])
				}
				if b["type"] == "url" {
					keys = slices.DeleteFunc(keys, func(k string) bool { return k == "maxLength" }) // warned about
				}
				for _, k := range keys {
					if !reflect.DeepEqual(a[k], b[k]) {
						t.Errorf("%s.%s: %v became %v", name, k, b[k], a[k])
					}
				}
			}
		})
	}
}

func contractVars(t *testing.T, file string) map[string]map[string]any {
	t.Helper()
	p, err := platform.New()
	if err != nil {
		t.Fatal(err)
	}
	c, _, err := loadContract(p, file)
	if err != nil {
		t.Fatal(err)
	}
	data, err := p.ContractJSON(c)
	if err != nil {
		t.Fatal(err)
	}
	var doc struct{ Vars map[string]map[string]any }
	if err := json.Unmarshal(data, &doc); err != nil {
		t.Fatal(err)
	}
	return doc.Vars
}

// TestVarlockSchemaPassesValuesThrough checks that an app under Varlock
// reads the strings the platform would give it, for every type.
func TestVarlockSchemaPassesValuesThrough(t *testing.T) {
	bin := varlockBin(t)
	contract := write(t, "contract.json", `{
	"apiVersion": "docuconf.dev/v1alpha1", "kind": "ConfigContract",
	"metadata": {"name": "wire", "generator": {"language": "go", "sdk": "test", "version": "1"}},
	"vars": {
		"QUOTES":   {"type": "string", "description": "Quotes and dollars", "default": "it's \"$HOME\" #1 \\d"},
		"LINES":    {"type": "string", "description": "Two lines", "default": "one $a\ntwo \"b\""},
		"DIGITS":   {"type": "string", "description": "@digits, not a decorator", "default": "0123"},
		"CODE":     {"type": "string", "description": "A pattern", "default": "AB-1.x", "pattern": "(?i)^[a-z]{2}-\\d+\\.x$"},
		"RATIO":    {"type": "float", "description": "A ratio", "default": 0.25, "min": 0, "max": 1},
		"ON":       {"type": "bool", "description": "A switch", "default": true},
		"GO":       {"type": "duration", "description": "Go duration", "default": "1m30s", "min": "1s"},
		"SECONDS":  {"type": "duration", "encoding": "seconds", "description": "Seconds", "default": "90s", "min": "1500ms", "max": "5m"},
		"ISO":      {"type": "duration", "encoding": "iso8601", "description": "ISO duration", "default": "90s"},
		"TIMESPAN": {"type": "duration", "encoding": "timespan", "description": "Timespan", "default": "90s"},
		"CSV":      {"type": "list", "items": "int", "description": "Numbers", "default": [1, 2], "separator": ";"},
		"JSON_LIST": {"type": "list", "items": "string", "encoding": "json", "description": "Strings", "default": ["a,b", "c"]},
		"LIMITS":   {"type": "json", "schema": {"type": "object"}, "description": "Limits", "default": {"a": 1}},
		"ANY_URL":  {"type": "url", "description": "Any URL", "default": "amqp://mq/vhost"}
	}}`)
	schema, errOut, code := docuconf(t, "varlock", "schema", "-contract", contract)
	if code != 0 {
		t.Fatalf("exit %d\n%s", code, errOut)
	}
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, ".env.schema"), []byte(schema), 0o644); err != nil {
		t.Fatal(err)
	}
	got, out, err := varlockRun(t, bin, dir, nil)
	if err != nil {
		t.Fatalf("%v\n%s\n%s", err, out, schema)
	}
	want := map[string]string{
		"QUOTES": `it's "$HOME" #1 \d`, "LINES": "one $a\ntwo \"b\"", "DIGITS": "0123", "CODE": "AB-1.x",
		"RATIO": "0.25", "ON": "true", "GO": "1m30s", "SECONDS": "90", "ISO": "PT90S", "TIMESPAN": "00:01:30",
		"CSV": "1;2", "JSON_LIST": `["a,b","c"]`, "LIMITS": `{"a":1}`, "ANY_URL": "amqp://mq/vhost",
	}
	for k, v := range want {
		if got[k] != v {
			t.Errorf("%s: want %q, got %q", k, v, got[k])
		}
	}
	for k, bad := range map[string]string{"CODE": "ABC", "SECONDS": "1", "GO": "90", "RATIO": "2", "CSV": "1;x"} {
		if _, _, err := varlockRun(t, bin, dir, map[string]string{k: bad}); err == nil {
			t.Errorf("varlock accepts %s=%q", k, bad)
		}
	}
}

// TestVarlockContract converts recorded facts, without Varlock: the ones
// the plugin wrote for the example give its committed contract.
func TestVarlockContract(t *testing.T) {
	facts, err := varlock.ParseFacts([]byte(read(t, "testdata/varlock/facts.json")))
	if err != nil {
		t.Fatal(err)
	}
	got, _, err := contractFromFacts(facts, varlock.Meta{Name: "orders-api", Version: "0.0.0"}, "")
	if err != nil {
		t.Fatal(err)
	}
	if want := read(t, filepath.Join(varlockExample, "contract.cue")); !sameContract([]byte(want), got) {
		t.Errorf("want\n%s\ngot\n%s", want, got)
	}
}

func TestVarlockSchemaCheck(t *testing.T) {
	schema, _, code := docuconf(t, "varlock", "schema", "-contract", billing)
	if code != 0 {
		t.Fatalf("exit %d", code)
	}
	file := write(t, ".env.schema", schema)
	if _, errOut, code := docuconf(t, "varlock", "schema", "-contract", billing, "-check", file); code != 0 {
		t.Errorf("-check of the same schema: exit %d\n%s", code, errOut)
	}
	stale := write(t, ".env.schema", strings.Replace(schema, "8080", "9090", 1))
	if _, errOut, code := docuconf(t, "varlock", "schema", "-contract", billing, "-check", stale); code != 1 || !strings.Contains(errOut, "+PORT='8080'") {
		t.Errorf("-check of a stale schema: exit %d\n%s", code, errOut)
	}
	if _, errOut, code := docuconf(t, "varlock", "schema", "-contract", shop); code != 2 || !strings.Contains(errOut, "-role") {
		t.Errorf("a contract with roles: exit %d\n%s", code, errOut)
	}
	if _, errOut, code := docuconf(t, "varlock"); code != 2 || !strings.Contains(errOut, "varlock export") {
		t.Errorf("no command: exit %d\n%s", code, errOut)
	}
}
