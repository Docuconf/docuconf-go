package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	sdk "github.com/docuconf/docuconf-go"

	"github.com/docuconf/docuconf-go/cmd/docuconf/internal/docs"
	"github.com/docuconf/docuconf-go/cmd/docuconf/internal/platform"
	"github.com/docuconf/docuconf-go/cmd/docuconf/internal/varlock"
)

const varlockUsage = `Usage:
  docuconf varlock export [-path .] [-name <service>] [-o contract.cue | -check contract.cue]
  docuconf varlock schema [-contract contract.cue] [-role <role>] [-o .env.schema | -check .env.schema]

For apps that use Varlock (https://varlock.dev).

  export  writes the contract of an app that declares its variables in a
          .env.schema, so the platform can check its values before deploy.
          The app needs no docuconf SDK: varlock run checks it at boot.
  schema  writes the .env.schema of an app that declares its variables with
          a docuconf SDK, for Varlock's local tooling.

Run "docuconf varlock <command> -h" for a command's flags.
`

// runVarlock implements docuconf varlock export and docuconf varlock schema.
func runVarlock(args []string, stdout, stderr io.Writer) error {
	if len(args) > 0 {
		switch args[0] {
		case "export":
			return runVarlockExport(args[1:], stdout, stderr)
		case "schema":
			return runVarlockSchema(args[1:], stdout, stderr)
		case "help", "-h", "-help", "--help":
			fmt.Fprint(stdout, varlockUsage)
			return nil
		}
	}
	fmt.Fprint(stderr, varlockUsage)
	return errors.New("want export or schema")
}

func runVarlockExport(args []string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("varlock export", flag.ContinueOnError)
	fs.SetOutput(stderr)
	var (
		path       = fs.String("path", ".", "the directory of the app's .env.schema, or one .env.* file")
		name       = fs.String("name", "", "service name, a DNS label (default: the directory's name)")
		appVersion = fs.String("app-version", "", "version or git SHA recorded in the contract")
		cuePkg     = fs.String("package", "", "CUE package clause (default: the name with _ for -)")
		bin        = fs.String("varlock", "", "the varlock program (default: the app's node_modules/.bin/varlock, else the one on PATH)")
		out        = fs.String("o", "", "write the contract here instead of stdout")
		check      = fs.String("check", "", "compare with this contract file instead of writing; exit 1 with a diff if it is out of date (metadata.generator.version is ignored)")
	)
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() > 0 {
		return fmt.Errorf("unexpected argument %q; name the schema with -path", fs.Arg(0))
	}
	if *out != "" && *check != "" {
		return errors.New("-o and -check cannot be used together")
	}
	dir := *path
	if info, err := os.Stat(dir); err != nil {
		return err
	} else if !info.IsDir() {
		dir = filepath.Dir(dir)
	}
	if *name == "" {
		abs, err := filepath.Abs(dir)
		if err != nil {
			return err
		}
		if *name = nameFromModule(filepath.Base(abs)); *name == "" {
			return fmt.Errorf("-name is required: cannot derive a service name (a DNS label) from the directory %s", abs)
		}
	}
	if *bin == "" {
		found, err := varlock.Find(dir)
		if err != nil {
			return err
		}
		*bin = found
	}

	facts, err := varlock.Read(*bin, *path)
	if err != nil {
		return err
	}
	contract, warnings, err := contractFromFacts(facts, varlock.Meta{Name: *name, AppVersion: *appVersion, Version: version}, *cuePkg)
	for _, w := range append(warnings, valueFiles(dir)...) {
		fmt.Fprintln(stderr, "warning: "+w)
	}
	if err != nil {
		return err
	}

	switch {
	case *check != "":
		have, err := os.ReadFile(*check)
		if err != nil {
			return err
		}
		if sameContract(have, contract) {
			return nil
		}
		fmt.Fprintf(stderr, "%s is out of date; regenerate it with docuconf varlock export -o %s\n", *check, *check)
		writeDiff(stderr, *check, "exported now", string(have), string(contract))
		return errStale
	case *out != "":
		return os.WriteFile(*out, contract, 0o644)
	}
	_, err = stdout.Write(contract)
	return err
}

// contractFromFacts converts a schema to contract.cue, checked against the
// meta-schema as every contract the CLI reads is.
func contractFromFacts(facts *varlock.Facts, meta varlock.Meta, pkg string) (contract []byte, warnings []string, err error) {
	doc, warnings, err := varlock.Contract(facts, meta)
	if err != nil {
		return nil, warnings, fmt.Errorf("the schema cannot be a contract yet:\n%w", err)
	}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(doc); err != nil {
		return nil, warnings, err
	}
	if contract, err = sdk.ContractCUE(buf.Bytes(), pkg); err != nil {
		return nil, warnings, err
	}
	p, err := platform.New()
	if err != nil {
		return nil, warnings, err
	}
	if _, err := p.ParseContract("contract.cue", contract); err != nil {
		return nil, warnings, err
	}
	return contract, warnings, nil
}

// valueFiles warns about .env.<environment> files. Varlock layers them over
// the schema by the current environment, and a contract has one default.
func valueFiles(dir string) []string {
	found, _ := filepath.Glob(filepath.Join(dir, ".env.*"))
	var names []string
	for _, f := range found {
		n := filepath.Base(f)
		switch strings.TrimPrefix(n, ".env.") {
		case "schema", "example", "sample", "template":
			continue
		}
		if strings.HasSuffix(n, ".local") {
			continue // one developer's machine
		}
		names = append(names, n)
	}
	if len(names) == 0 {
		return nil
	}
	return []string{strings.Join(names, ", ") + ": values set there are not in the contract; it has the ones in .env.schema, for every environment"}
}

func runVarlockSchema(args []string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("varlock schema", flag.ContinueOnError)
	fs.SetOutput(stderr)
	var (
		contract = fs.String("contract", "contract.cue", "the service's contract")
		role     = fs.String("role", "", "the role to write the schema for, for a contract that declares roles (DOCUCONF_ROLE)")
		out      = fs.String("o", "", "write the schema here instead of stdout")
		check    = fs.String("check", "", "compare with this file instead of writing; exit 1 with a diff if it is out of date")
	)
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() > 0 {
		return fmt.Errorf("unexpected argument %q; name the contract with -contract", fs.Arg(0))
	}
	if *out != "" && *check != "" {
		return errors.New("-o and -check cannot be used together")
	}
	p, err := platform.New()
	if err != nil {
		return err
	}
	c, _, err := loadContract(p, *contract)
	if err != nil {
		return err
	}
	if c, err = forRole(p, c, *role); err != nil {
		return err
	}
	contractJSON, err := p.ContractJSON(c)
	if err != nil {
		return err
	}
	// The docs model has each default as the process sees it.
	model, err := docs.Build(contractJSON)
	if err != nil {
		return err
	}
	defaults := map[string]string{}
	for _, g := range model.Groups {
		for _, in := range g.Inputs {
			if in.Kind == docs.KindVar && len(in.DefaultEnv) == 1 && in.DefaultEnv[0].Name == in.Name {
				defaults[in.Name] = in.DefaultEnv[0].Value
			}
		}
	}
	schema, warnings, err := varlock.Schema(contractJSON, defaults)
	if err != nil {
		return err
	}
	for _, w := range warnings {
		fmt.Fprintln(stderr, "warning: "+w)
	}

	switch {
	case *check != "":
		have, err := os.ReadFile(*check)
		if err != nil {
			return err
		}
		if bytes.Equal(have, schema) {
			return nil
		}
		fmt.Fprintf(stderr, "%s is out of date; regenerate it with docuconf varlock schema -contract %s -o %s\n", *check, *contract, *check)
		writeDiff(stderr, *check, "generated now", string(have), string(schema))
		return errStale
	case *out != "":
		return os.WriteFile(*out, schema, 0o644)
	}
	_, err = stdout.Write(schema)
	return err
}
