package goparser

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"regexp"
	"strings"

	"github.com/mvadly/mvspec/internal/config"
	"github.com/mvadly/mvspec/internal/generator"
	"github.com/mvadly/mvspec/internal/scanner"
	"github.com/mvadly/mvspec/internal/util"
)

type Parser struct {
	cfg    *config.Config
	fset   token.FileSet
	files  map[string]*ast.File
	routes []Route
	types  map[string]*TypeInfo
	operas []Operation
}

type Route struct {
	Path    string
	Method  string
	Handler string
}

type TypeInfo struct {
	Name   string
	Fields []Field
}

type Field struct {
	Name    string
	Type    string
	JSONTag string
	FormTag string
}

type Annotation struct {
	Summary     string
	Description string
	Tags        []string
	Accept      string
	Produce     string
	Params      []Param
	Success     []Response
	Failure     []Response
	Examples    []Example
	Router      string
	Security    []string
}

type Example struct {
	Name     string
	Code     int
	Request  string
	Response string
}

type Param struct {
	Name        string
	In          string
	Type        string
	Required    bool
	Description string
}

type Response struct {
	Code           int
	Type           string
	Description    string
	Example        string
	RequestExample string
}

type Operation struct {
	Path       string
	Method     string
	Handler    string
	Annotation *Annotation
}

func Generate(cfg *config.Config) error {
	p := &Parser{
		cfg:    cfg,
		files:  make(map[string]*ast.File),
		routes: []Route{},
		types:  make(map[string]*TypeInfo),
	}

	if err := p.scanFiles(); err != nil {
		return fmt.Errorf("scan files: %w", err)
	}

	if err := p.parseRoutes(); err != nil {
		return fmt.Errorf("parse routes: %w", err)
	}

	if err := p.parseAnnotations(); err != nil {
		return fmt.Errorf("parse annotations: %w", err)
	}

	if cfg.ParseTypes {
		if err := p.parseTypes(); err != nil {
			return fmt.Errorf("parse types: %w", err)
		}
	}

	spec := p.generateSpec()

	return generator.Write(cfg.Output, spec)
}

func (p *Parser) scanFiles() error {
	excludeMap := make(map[string]bool)
	for _, e := range p.cfg.Exclude {
		excludeMap[e] = true
	}

	scanner.WalkDir(".", excludeMap, func(path, name string) {
		if !strings.HasSuffix(name, ".go") {
			return
		}
		if strings.HasSuffix(name, "_test.go") {
			return
		}

		f, err := parser.ParseFile(&p.fset, path, nil, parser.ParseComments)
		if err != nil {
			return
		}
		p.files[path] = f
	})
	return nil
}

func (p *Parser) parseRoutes() error {
	for _, f := range p.files {
		for _, decl := range f.Decls {
			funcDecl, ok := decl.(*ast.FuncDecl)
			if !ok {
				continue
			}

			groupMap := make(map[string]string)

			ast.Inspect(funcDecl.Body, func(node ast.Node) bool {
				switch n := node.(type) {
				case *ast.AssignStmt:
					if len(n.Rhs) > 0 {
						if call, ok := n.Rhs[0].(*ast.CallExpr); ok {
							if sel, ok := call.Fun.(*ast.SelectorExpr); ok && sel.Sel.Name == "Group" {
								if len(call.Args) > 0 {
									if lit, ok := call.Args[0].(*ast.BasicLit); ok {
										prefix := strings.Trim(lit.Value, `"`)
										if len(n.Lhs) > 0 {
											if ident, ok := n.Lhs[0].(*ast.Ident); ok {
												groupMap[ident.Name] = prefix
											}
										}
									}
								}
							}
						}
					}
				case *ast.CallExpr:
					sel, ok := n.Fun.(*ast.SelectorExpr)
					if !ok {
						return true
					}

					switch sel.Sel.Name {
					case "GET", "POST", "PUT", "DELETE", "PATCH", "OPTIONS", "HEAD":
						if len(n.Args) >= 2 {
							pathArg := ""
							if lit, ok := n.Args[0].(*ast.BasicLit); ok {
								pathArg = strings.Trim(lit.Value, `"`)
							}
							var handlerName string
							if ident, ok := n.Args[1].(*ast.Ident); ok {
								handlerName = ident.Name
							} else if sel2, ok := n.Args[1].(*ast.SelectorExpr); ok {
								handlerName = sel2.Sel.Name
							}

							var fullPath string
							if ident, ok := sel.X.(*ast.Ident); ok {
								if prefix, exists := groupMap[ident.Name]; exists {
									fullPath = prefix + pathArg
								} else {
									fullPath = pathArg
								}
							} else {
								fullPath = pathArg
							}

							route := Route{
								Path:    fullPath,
								Method:  strings.ToUpper(sel.Sel.Name),
								Handler: handlerName,
							}
							p.routes = append(p.routes, route)
						}
					}
				}
				return true
			})
		}
	}

	return nil
}

func (p *Parser) parseAnnotations() error {
	annoPattern := regexp.MustCompile(`@(\w+)\s+(.*)`)

	for _, f := range p.files {
		for _, decl := range f.Decls {
			funcDecl, ok := decl.(*ast.FuncDecl)
			if !ok {
				continue
			}

			handlerName := funcDecl.Name.Name
			if funcDecl.Doc == nil {
				continue
			}

			var anno Annotation

			for _, comment := range funcDecl.Doc.List {
				line := comment.Text[1:]
				line = strings.ReplaceAll(line, "\t", " ")

				parts := annoPattern.FindStringSubmatch(line)
				if len(parts) < 3 {
					continue
				}

				value := strings.TrimSpace(parts[2])
				switch parts[1] {
				case "Summary":
					anno.Summary = value
				case "Description":
					anno.Description = value
				case "Tags":
					anno.Tags = splitTags(value)
				case "Accept":
					anno.Accept = value
				case "Produce":
					anno.Produce = value
				case "Param":
					if param := parseParam(value); param != nil {
						anno.Params = append(anno.Params, *param)
					}
				case "Success":
					if resp := parseResponse(value, true); resp != nil {
						anno.Success = append(anno.Success, *resp)
					}
				case "Failure":
					if resp := parseResponse(value, false); resp != nil {
						anno.Failure = append(anno.Failure, *resp)
					}
				case "Router":
					anno.Router = value
			case "Example":
				if ex := parseExample(value); ex != nil {
					anno.Examples = append(anno.Examples, *ex)
				}
			case "Security":
				anno.Security = append(anno.Security, value)
			}
			}

			if anno.Summary != "" || anno.Router != "" {
				p.operas = append(p.operas, Operation{
					Handler:    handlerName,
					Annotation: &anno,
				})
			}
		}
	}

	return nil
}

func (p *Parser) parseTypes() error {
	for _, f := range p.files {
		for _, decl := range f.Decls {
			genDecl, ok := decl.(*ast.GenDecl)
			if !ok || genDecl.Tok != token.TYPE {
				continue
			}

			for _, spec := range genDecl.Specs {
				typeSpec, ok := spec.(*ast.TypeSpec)
				if !ok {
					continue
				}

				structType, ok := typeSpec.Type.(*ast.StructType)
				if !ok {
					continue
				}

				info := &TypeInfo{Name: typeSpec.Name.Name}

				for _, field := range structType.Fields.List {
					if len(field.Names) == 0 {
						continue
					}

					fieldName := field.Names[0].Name
					typeName := typeToString(field.Type)
					jsonTag := strings.ToLower(fieldName)
					
					// Extract form tag from struct tag
					formTag := ""
					if field.Tag != nil {
						tagStr := field.Tag.Value
						// Parse form:"tagname" from tag string
						re := regexp.MustCompile(`form:"([^"]+)"`)
						matches := re.FindStringSubmatch(tagStr)
						if len(matches) > 1 {
							formTag = matches[1]
							// Handle array notation like "img_business_file[]"
							formTag = strings.TrimSuffix(formTag, "[]")
						}
					}

					info.Fields = append(info.Fields, Field{
						Name:    fieldName,
						Type:    typeName,
						JSONTag: jsonTag,
						FormTag: formTag,
					})
				}

				p.types[info.Name] = info
			}
		}
	}

	return nil
}

func (p *Parser) generateSpec() *generator.OpenAPISpec {
	spec := &generator.OpenAPISpec{
		OpenAPI: "3.0.3",
		Info: generator.Info{
			Title:       p.cfg.Title,
			Version:     p.cfg.Version,
			Description: p.cfg.Description,
		},
		Paths: make(map[string]map[string]generator.Operation),
		Components: generator.Components{
			Schemas: make(map[string]generator.Schema),
		},
	}

	// Use servers from config if defined, otherwise fallback to Host+BasePath
	if len(p.cfg.Servers) > 0 {
		servers := make([]generator.Server, len(p.cfg.Servers))
		for i, s := range p.cfg.Servers {
			servers[i] = generator.Server{
				URL:         s.URL,
				Description: s.Description,
			}
		}
		spec.Servers = servers
	} else if p.cfg.Host != "" {
		spec.Servers = []generator.Server{
			{URL: p.cfg.Host + p.cfg.BasePath},
		}
	}

	for _, route := range p.routes {
		fullPath := route.Path
		if !strings.HasPrefix(fullPath, "/") {
			fullPath = "/" + fullPath
		}

		if spec.Paths[fullPath] == nil {
			spec.Paths[fullPath] = make(map[string]generator.Operation)
		}

		var op generator.Operation
		anno := p.findAnnotation(route, fullPath)

		if anno != nil {
			p.applyAnnotation(&op, anno)
		} else if route.Handler != "" {
			op.Summary = route.Handler
		}

		spec.Paths[fullPath][strings.ToLower(route.Method)] = op
	}

	for name, t := range p.types {
		schema := generator.Schema{
			Type:       "object",
			Properties: make(map[string]generator.Schema),
		}

		for _, f := range t.Fields {
			propTag := f.JSONTag
			if f.FormTag != "" {
				propTag = f.FormTag
			}

			typeForCheck := f.Type
			isFileType := strings.Contains(typeForCheck, "FileHeader") ||
				strings.Contains(typeForCheck, "multipart") ||
				strings.Contains(typeForCheck, "file")

			prop := generator.Schema{
				Type: "object",
			}
			if isFileType {
				prop.Format = "binary"
				prop.Type = "string"
			} else if f.Type == "string" || f.Type == "int" || f.Type == "int64" || f.Type == "bool" ||
				f.Type == "float64" || f.Type == "uint" || f.Type == "uint64" {
				prop.Type = inferJSONType(f.Type)
			}
			schema.Properties[propTag] = prop
		}

		spec.Components.Schemas[name] = schema
	}

	return spec
}

// findAnnotation finds the matching annotation for a route by trying multiple strategies.
func (p *Parser) findAnnotation(route Route, fullPath string) *Annotation {
	for _, o := range p.operas {
		// Strategy 1: Match by handler name
		if o.Handler == route.Handler {
			return o.Annotation
		}

		// Strategy 2: Match by router path + method in annotation
		if o.Annotation.Router != "" {
			routerPath := util.ExtractPathFromRouter(o.Annotation.Router)
			routerMethod := util.ExtractMethodFromRouter(o.Annotation.Router)
			if routerPath == fullPath && (routerMethod == "" || routerMethod == strings.ToUpper(route.Method)) {
				return o.Annotation
			}
		}

		// Strategy 3: Match by handler method name similarity + router path
		routeMethod := util.ExtractMethodFromHandler(route.Handler)
		if routeMethod != "" && util.ContainsIgnoreCase(o.Handler, routeMethod) {
			if o.Annotation.Router == "" {
				return o.Annotation
			}
			routerPath := util.ExtractPathFromRouter(o.Annotation.Router)
			if routerPath == fullPath {
				return o.Annotation
			}
		}
	}
	return nil
}

// applyAnnotation applies annotation data to an operation.
func (p *Parser) applyAnnotation(op *generator.Operation, anno *Annotation) {
	op.Summary = anno.Summary
	op.Description = anno.Description
	op.Tags = anno.Tags

	for _, param := range anno.Params {
		// Create request body for "body" type OR "@Param body formData TypeName" (struct body)
		isBodyParam := param.In == "body" || (param.In == "formData" && param.Name == "body")
		if isBodyParam {
			schemaRef := param.Type
			if !strings.HasPrefix(schemaRef, "#/") {
				if strings.HasPrefix(schemaRef, "{") {
					schemaRef = strings.Trim(schemaRef, "{}")
				}
				schemaRef = "#/components/schemas/" + schemaRef
			}
			schemaRef = util.CleanRef(schemaRef)

			contentType := "application/json"
			if anno.Accept != "" {
				contentType = normalizeContentType(strings.TrimSpace(anno.Accept))
			}
			// Override content type for formData params
			if param.In == "formData" {
				contentType = "multipart/form-data"
				if strings.Contains(anno.Accept, "application/x-www-form-urlencoded") {
					contentType = "application/x-www-form-urlencoded"
				}
			}

			op.RequestBody = &generator.RequestBody{
				Description: param.Description,
				Required:    param.Required,
				Content: map[string]generator.MediaType{
					contentType: {
						Schema: generator.Schema{Ref: schemaRef},
					},
				},
			}
			continue
		}

		// Detect file type for individual parameters
		schemaType := param.Type
		schemaFormat := ""
		if param.Type == "file" {
			schemaType = "string"
			schemaFormat = "binary"
		}

		pm := generator.Parameter{
			Name:        param.Name,
			In:          param.In,
			Required:    param.Required,
			Description: param.Description,
			Schema:      generator.Schema{Type: schemaType, Format: schemaFormat},
		}
		op.Parameters = append(op.Parameters, pm)
	}

	for _, succ := range anno.Success {
		respRef := util.CleanRef(succ.Type)
		examples := []generator.Example{}
		if ex := util.ParseJSONExample(succ.Example); ex != nil || util.ParseJSONExample(succ.RequestExample) != nil {
			examples = append(examples, generator.Example{
				Name:     succ.Description,
				Request:  util.ParseJSONExample(succ.RequestExample),
				Response: util.ParseJSONExample(succ.Example),
			})
		}
		for _, ex := range anno.Examples {
			if ex.Code == succ.Code {
				examples = append(examples, generator.Example{
					Name:     ex.Name,
					Request:  util.ParseJSONExample(ex.Request),
					Response: util.ParseJSONExample(ex.Response),
				})
			}
		}
		resp := generator.Response{
			Description: succ.Description,
			Content: map[string]generator.MediaType{
				"application/json": {
					Schema: generator.Schema{Ref: respRef},
				},
			},
			Examples: examples,
		}
		if op.Responses == nil {
			op.Responses = make(map[string]generator.Response)
		}
		op.Responses[fmt.Sprintf("%d", succ.Code)] = resp
	}

	for _, fail := range anno.Failure {
		respRef := util.CleanRef(fail.Type)
		examples := []generator.Example{}
		if ex := util.ParseJSONExample(fail.Example); ex != nil || util.ParseJSONExample(fail.RequestExample) != nil {
			examples = append(examples, generator.Example{
				Name:     fail.Description,
				Request:  util.ParseJSONExample(fail.RequestExample),
				Response: util.ParseJSONExample(fail.Example),
			})
		}
		for _, ex := range anno.Examples {
			if ex.Code == fail.Code {
				examples = append(examples, generator.Example{
					Name:     ex.Name,
					Request:  util.ParseJSONExample(ex.Request),
					Response: util.ParseJSONExample(ex.Response),
				})
			}
		}
		resp := generator.Response{
			Description: fail.Description,
			Content: map[string]generator.MediaType{
				"application/json": {
					Schema: generator.Schema{Ref: respRef},
				},
			},
			Examples: examples,
		}
		if op.Responses == nil {
			op.Responses = make(map[string]generator.Response)
		}
		op.Responses[fmt.Sprintf("%d", fail.Code)] = resp
	}
}

func splitTags(s string) []string {
	var tags []string
	for _, t := range strings.Split(s, ",") {
		t = strings.TrimSpace(t)
		if t != "" {
			tags = append(tags, t)
		}
	}
	return tags
}

func normalizeContentType(ct string) string {
	aliases := map[string]string{
		"json":  "application/json",
		"xml":   "application/xml",
		"html":  "text/html",
		"text":  "text/plain",
		"form":  "application/x-www-form-urlencoded",
		"multipart": "multipart/form-data",
	}
	if normalized, ok := aliases[strings.ToLower(ct)]; ok {
		return normalized
	}
	return ct
}

func parseParam(s string) *Param {
	parts := strings.Fields(s)
	if len(parts) < 5 {
		return nil
	}

	required := parts[3] == "true"
	return &Param{
		Name:        parts[0],
		In:          parts[1],
		Type:        parts[2],
		Required:    required,
		Description: strings.Join(parts[4:], " "),
	}
}

func parseResponse(s string, success bool) *Response {
	s = strings.TrimSpace(s)

	re := regexp.MustCompile(`^(\d+)\s*(?:\{object\})?\s*(\S+)\s*"([^"]+)"`)
	matches := re.FindStringSubmatch(s)

	if len(matches) < 4 {
		parts := strings.Fields(s)
		if len(parts) < 3 {
			return nil
		}
		code := 200
		fmt.Sscanf(parts[0], "%d", &code)
		return &Response{
			Code:        code,
			Type:        parts[1],
			Description: strings.Join(parts[2:], " "),
		}
	}

	code := 200
	fmt.Sscanf(matches[1], "%d", &code)

	remainder := s[len(matches[0]):]
	responseExample := ""
	requestExample := ""

	if idx := strings.Index(remainder, "request:"); idx != -1 {
		responseExample = strings.TrimSpace(remainder[:idx])
		reqPart := strings.TrimSpace(remainder[idx+8:])
		if idx := strings.Index(reqPart, "//"); idx > 0 {
			reqPart = strings.TrimSpace(reqPart[:idx])
		}
		requestExample = reqPart
	} else {
		responseExample = strings.TrimSpace(remainder)
	}

	return &Response{
		Code:           code,
		Type:           matches[2],
		Description:    matches[3],
		Example:        responseExample,
		RequestExample: requestExample,
	}
}

func parseExample(s string) *Example {
	s = strings.TrimSpace(s)
	if s == "" {
		return nil
	}

	nameRe := regexp.MustCompile(`^"([^"]+)"`)
	nameMatch := nameRe.FindStringSubmatch(s)
	if len(nameMatch) < 2 {
		return nil
	}
	name := nameMatch[1]
	remainder := strings.TrimSpace(s[len(nameMatch[0]):])

	code := 200
	if len(remainder) > 0 && remainder[0] >= '0' && remainder[0] <= '9' {
		codeEnd := 0
		for codeEnd < len(remainder) && remainder[codeEnd] >= '0' && remainder[codeEnd] <= '9' {
			codeEnd++
		}
		fmt.Sscanf(remainder[:codeEnd], "%d", &code)
		remainder = strings.TrimSpace(remainder[codeEnd:])
	}

	requestJSON := ""
	responseJSON := ""

	reqIdx := strings.Index(remainder, "request:")
	respIdx := strings.Index(remainder, "response:")

	if reqIdx != -1 && (respIdx == -1 || reqIdx < respIdx) {
		responseJSON = strings.TrimSpace(remainder[:reqIdx])
		reqPart := remainder[reqIdx+8:]
		if respIdx != -1 {
			requestJSON = strings.TrimSpace(reqPart[:respIdx-(reqIdx+8)])
			respPart := strings.TrimSpace(remainder[respIdx+9:])
			if idx := strings.Index(respPart, "//"); idx > 0 {
				respPart = strings.TrimSpace(respPart[:idx])
			}
			responseJSON = respPart
		} else {
			if idx := strings.Index(reqPart, "//"); idx > 0 {
				reqPart = reqPart[:idx]
			}
			requestJSON = strings.TrimSpace(reqPart)
		}
	} else if respIdx != -1 {
		requestJSON = strings.TrimSpace(remainder[:respIdx])
		respPart := strings.TrimSpace(remainder[respIdx+9:])
		if idx := strings.Index(respPart, "//"); idx > 0 {
			respPart = strings.TrimSpace(respPart[:idx])
		}
		responseJSON = respPart
	} else {
		responseJSON = strings.TrimSpace(remainder)
	}

	return &Example{
		Name:     name,
		Code:     code,
		Request:  requestJSON,
		Response: responseJSON,
	}
}

func typeToString(expr ast.Expr) string {
	switch t := expr.(type) {
	case *ast.Ident:
		return t.Name
	case *ast.StarExpr:
		return "*" + typeToString(t.X)
	case *ast.ArrayType:
		return "array" + typeToString(t.Elt)
	case *ast.MapType:
		return "map"
	case *ast.InterfaceType:
		return "interface{}"
	case *ast.SelectorExpr:
		return t.Sel.Name
	case *ast.IndexExpr:
		return typeToString(t.X)
	case *ast.IndexListExpr:
		return typeToString(t.X)
	default:
		return "object"
	}
}

func inferJSONType(goType string) string {
	switch goType {
	case "string":
		return "string"
	case "int", "int64", "int32", "int16", "int8", "uint", "uint64":
		return "integer"
	case "float64", "float32":
		return "number"
	case "bool":
		return "boolean"
	case "file", "*os.File":
		return "string"
	case "array":
		return "object"
	default:
		if strings.Contains(goType, "FileHeader") || strings.Contains(goType, "multipart") {
			return "string"
		}
		return "object"
	}
}


