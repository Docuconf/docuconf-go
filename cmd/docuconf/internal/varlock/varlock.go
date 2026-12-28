// Package varlock converts between docuconf contracts and Varlock's
// .env.schema files (https://varlock.dev, the @env-spec format).
//
// The two describe the same thing from different ends. Varlock's schema is
// written by hand beside the app, and Varlock reads it at boot; a contract
// is read by the platform before deploy. Contract makes the second from the
// first, so an app that uses Varlock needs no docuconf SDK. Schema makes
// the first from the second, so an app that uses an SDK gets Varlock's
// local tooling without declaring anything twice.
package varlock

import (
	"bytes"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
)

//go:embed plugin.cjs
var pluginSource []byte

// Facts is what a schema declares, as plugin.cjs writes it.
type Facts struct {
	// CurrentEnv is the variable @currentEnv names, or "".
	CurrentEnv string `json:"currentEnv"`
	Items      []Item `json:"items"`
}

// Item is one variable of a schema.
type Item struct {
	Key         string `json:"key"`
	Description string `json:"description"`
	Type        Type   `json:"type"`
	// DynamicType is set when an option of the type, or the whole type, is
	// computed, so Type is only what is known without resolving it.
	DynamicType bool   `json:"dynamicType"`
	Required    bool   `json:"required"`
	RequiredIf  *Node  `json:"requiredIf"`
	Sensitive   bool   `json:"sensitive"`
	Value       *Node  `json:"value"`
	Example     string `json:"example"`
	Deprecated  bool   `json:"deprecated"`
	Deprecation string `json:"deprecation"`
	Links       []Link `json:"links"`
	// Problems are Varlock's own errors in the item's declaration.
	Problems []string `json:"problems"`
}

// Type is a data type with the options it was given.
type Type struct {
	Name string `json:"name"`
	Args []any  `json:"args"`
}

// Node is a value written in the schema, or a function that computes one.
type Node struct {
	Value any    `json:"value"`
	Fn    string `json:"fn"`
	Args  []Node `json:"args"`
	// Hidden is a sensitive item's own value, which is never written out.
	Hidden bool `json:"hidden"`
}

// Link is a @docs link.
type Link struct {
	URL         string `json:"url"`
	Description string `json:"description"`
}

// ParseFacts reads the plugin's output.
func ParseFacts(data []byte) (*Facts, error) {
	var f Facts
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber() // 9007199254740993 must not become a float64
	if err := dec.Decode(&f); err != nil {
		return nil, fmt.Errorf("reading what Varlock declared: %w", err)
	}
	return &f, nil
}

// Read asks Varlock what the schema at path declares: a directory holding a
// .env.schema, or one .env.* file. bin is the varlock program.
//
// It writes a schema of its own to a temporary directory beside the app's,
// which loads the plugin and imports the app's, and runs varlock codegen
// on it. The app's files are not changed, its own code generators do not
// run (they are skipped in an imported schema), and no value is resolved.
func Read(bin, path string) (*Facts, error) {
	info, err := os.Stat(path)
	if err != nil {
		return nil, err
	}
	dir, target := path, "../"
	if !info.IsDir() {
		dir, target = filepath.Split(path)
		if !strings.HasPrefix(target, ".env.") {
			return nil, fmt.Errorf("%s: Varlock imports only files whose names start with .env. (or give the directory)", path)
		}
		if strings.ContainsAny(target, " \t\n,()#'\"") {
			return nil, fmt.Errorf("%s: unsupported character in the file name", path)
		}
		target = "../" + target
	} else if _, err := os.Stat(filepath.Join(path, ".env.schema")); err != nil {
		return nil, fmt.Errorf("no .env.schema in %s; varlock init creates one", path)
	}
	if dir == "" {
		dir = "."
	}
	tmp, err := os.MkdirTemp(dir, "_docuconf_varlock_")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(tmp)
	entry := "# @plugin(./docuconf.cjs)\n# @generateDocuconfFacts(path=./facts.json)\n# @import(" + target + ")\n# ---\n"
	for name, data := range map[string][]byte{"docuconf.cjs": pluginSource, ".env.schema": []byte(entry)} {
		if err := os.WriteFile(filepath.Join(tmp, name), data, 0o600); err != nil {
			return nil, err
		}
	}
	// A trailing slash is how varlock tells a directory from a file.
	cmd := exec.Command(bin, "codegen", "--path", filepath.ToSlash(tmp)+"/")
	var out bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &out
	if err := cmd.Run(); err != nil {
		if msg := strings.TrimSpace(ansiRe.ReplaceAllString(out.String(), "")); msg != "" {
			return nil, fmt.Errorf("varlock could not read the schema (%v):\n%s", err, msg)
		}
		return nil, fmt.Errorf("running %s: %w", bin, err)
	}
	data, err := os.ReadFile(filepath.Join(tmp, "facts.json"))
	if err != nil {
		return nil, fmt.Errorf("varlock wrote nothing for the docuconf plugin: %w", err)
	}
	return ParseFacts(data)
}

var ansiRe = regexp.MustCompile("\x1b\\[[0-9;]*m")

// Find returns the varlock program to run: the one installed in the app's
// node_modules (dir's or a parent's), else the one on PATH.
func Find(dir string) (string, error) {
	abs, err := filepath.Abs(dir)
	if err != nil {
		return "", err
	}
	for d := abs; ; d = filepath.Dir(d) {
		if bin, err := exec.LookPath(filepath.Join(d, "node_modules", ".bin", "varlock")); err == nil {
			return bin, nil
		}
		if d == filepath.Dir(d) {
			break
		}
	}
	bin, err := exec.LookPath("varlock")
	if err != nil {
		return "", errors.New("varlock is not installed: add it to the app (npm install varlock) or to PATH (https://varlock.dev), or name it with -varlock")
	}
	return bin, nil
}
