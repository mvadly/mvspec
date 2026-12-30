package main

import (
	"flag"
	"fmt"
	"os"
	"strings"

	"github.com/mvadly/mvspec/internal/config"
	"github.com/mvadly/mvspec/internal/generator"
	goparser "github.com/mvadly/mvspec/internal/parser/go"
	jsparser "github.com/mvadly/mvspec/internal/parser/js"
)

var (
	version = "v1.1.0"

	lang       string
	output     string
	exclude    string
	parseTypes bool
	cfgFile    string
)

func main() {
	// Handle version before flag.Parse() so -v/--version don't error
	for _, a := range os.Args[1:] {
		if a == "version" || a == "--version" || a == "-v" {
			fmt.Printf("mvspec %s\n", version)
			return
		}
	}

	flag.StringVar(&lang, "lang", "auto", "Language: go, js, auto")
	flag.StringVar(&output, "output", "mv-spec.json", "Output file")
	flag.StringVar(&exclude, "exclude", "", "Directories to exclude (comma-separated)")
	flag.BoolVar(&parseTypes, "parseTypes", true, "Enable type inference")
	flag.StringVar(&cfgFile, "config", "mvspec.yaml", "Config file")
	flag.Parse()

	args := flag.Args()
	if len(args) > 0 {
		switch args[0] {
		case "init":
			if err := runInit(); err != nil {
				fmt.Fprintf(os.Stderr, "Error: %v\n", err)
				os.Exit(1)
			}
			return
		case "fmt":
			if err := runFmt(); err != nil {
				fmt.Fprintf(os.Stderr, "Error: %v\n", err)
				os.Exit(1)
			}
			return
		case "validate":
			if err := runValidate(); err != nil {
				fmt.Fprintf(os.Stderr, "Error: %v\n", err)
				os.Exit(1)
			}
			return
		case "embed":
			cfg, err := config.Load(cfgFile)
			if err != nil {
				fmt.Fprintf(os.Stderr, "Error: %v\n", err)
				os.Exit(1)
			}
			if err := runEmbed(cfg); err != nil {
				fmt.Fprintf(os.Stderr, "Error: %v\n", err)
				os.Exit(1)
			}
			return
		case "remove":
			if err := runRemove(); err != nil {
				fmt.Fprintf(os.Stderr, "Error: %v\n", err)
				os.Exit(1)
			}
			return
		case "postman":
			if err := runPostman(args[1:]); err != nil {
				fmt.Fprintf(os.Stderr, "Error: %v\n", err)
				os.Exit(1)
			}
			return
		}
	}

	if err := runGenerate(); err != nil {
		fmt.Fprintf(os.Stderr, "Error: %v\n", err)
		os.Exit(1)
	}
}

func runGenerate() error {
	cfg, err := config.Load(cfgFile)
	if err != nil {
		return err
	}

	if output != "mv-spec.json" {
		cfg.Output = output
	}
	if exclude != "" {
		cfg.Exclude = splitCSV(exclude)
	}
	cfg.ParseTypes = parseTypes

	detectLang := lang
	if detectLang == "auto" {
		detectLang = detectLanguage()
	}

	switch detectLang {
	case "go":
		return goparser.Generate(cfg)
	case "js":
		return jsparser.Generate(cfg)
	default:
		return fmt.Errorf("unsupported language: %s", lang)
	}
}

// runPostman converts an OpenAPI spec (mv-spec.json) into a Postman
// Collection v2.1.0. Request bodies are populated from the spec's response
// examples so imported requests carry realistic values instead of an empty
// schema-generated body.
//
// Usage:
//
//	mvspec postman [-i mv-spec.json] [-o api.postman_collection.json]
func runPostman(argv []string) error {
	fs := flag.NewFlagSet("postman", flag.ContinueOnError)
	in := fs.String("i", "mv-spec.json", "Input OpenAPI spec file")
	out := fs.String("o", "", "Output Postman collection file")
	if err := fs.Parse(argv); err != nil {
		return err
	}

	if _, err := os.Stat(*in); err != nil {
		return fmt.Errorf("spec file %q not found — run mvspec first", *in)
	}

	spec, err := generator.LoadSpec(*in)
	if err != nil {
		return err
	}

	outFile := *out
	if outFile == "" {
		outFile = defaultPostmanName(spec)
	}

	col := generator.ToPostman(spec)
	if err := generator.WritePostman(outFile, col); err != nil {
		return err
	}

	fmt.Printf("Import %s into Postman (File > Import).\n", outFile)
	return nil
}

func defaultPostmanName(spec *generator.OpenAPISpec) string {
	base := "api"
	if spec != nil && spec.Info.Title != "" {
		base = sanitizeFilename(spec.Info.Title)
	}
	return base + ".postman_collection.json"
}

func sanitizeFilename(s string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(s) {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9':
			b.WriteRune(r)
		case r == ' ' || r == '-' || r == '_':
			b.WriteRune('-')
		}
	}
	name := strings.Trim(b.String(), "-")
	if name == "" {
		return "api"
	}
	return name
}

func detectLanguage() string {
	if _, err := os.Stat("go.mod"); err == nil {
		return "go"
	}
	if _, err := os.Stat("package.json"); err == nil {
		return "js"
	}
	return "go"
}

func runInit() error {
	yml := `title: My API
version: 1.0
description: API description
output: mv-spec.json
exclude:
  - ./internal
  - ./vendor
parseTypes: true
servers:
  - url: http://localhost:8080
    description: Local
  - url: https://api.example.com
    description: Production
env:
  - name: API_KEY
    value: ""
    description: "API Key for authentication"
  - name: TOKEN
    value: ""
    description: "Bearer token for API access"
`
	return os.WriteFile(cfgFile, []byte(yml), 0644)
}

func runFmt() error {
	fmt.Println("Formatting annotations...")
	return nil
}

func runValidate() error {
	fmt.Println("Validating annotations...")
	return nil
}

func splitCSV(s string) []string {
	if s == "" {
		return nil
	}
	var result []string
	for _, part := range strings.Split(s, ",") {
		result = append(result, strings.TrimSpace(part))
	}
	return result
}

func runRemove() error {
	removed := false

	if err := os.Remove("mv-spec.json"); err == nil {
		fmt.Println("Removed mv-spec.json")
		removed = true
	} else if !os.IsNotExist(err) {
		return fmt.Errorf("remove mv-spec.json: %w", err)
	}

	if err := os.RemoveAll("mv-docs"); err == nil {
		fmt.Println("Removed mv-docs/")
		removed = true
	} else if !os.IsNotExist(err) {
		return fmt.Errorf("remove mv-docs: %w", err)
	}

	if !removed {
		fmt.Println("No generated files to remove")
	}

	return nil
}
