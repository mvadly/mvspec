package generator

import (
	"encoding/json"
	"fmt"
	"os"
	"sort"
	"strings"
)

// Postman Collection v2.1.0 schema types.
// https://schema.postman.com/json/collection/v2.1.0/collection.json

const postmanSchemaURL = "https://schema.getpostman.com/json/collection/v2.1.0/collection.json"

// PostmanCollection is the root object of a Postman Collection v2.1.0.
type PostmanCollection struct {
	Info     PostmanInfo       `json:"info"`
	Item     []PostmanItem     `json:"item"`
	Variable []PostmanVariable `json:"variable,omitempty"`
}

type PostmanInfo struct {
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
	Schema      string `json:"schema"`
}

type PostmanVariable struct {
	Key   string `json:"key"`
	Value string `json:"value"`
	Type  string `json:"type,omitempty"`
}

// PostmanItem is either a folder (has Item) or a request (has Request).
type PostmanItem struct {
	Name     string            `json:"name"`
	Item     []PostmanItem     `json:"item,omitempty"`
	Request  *PostmanRequest   `json:"request,omitempty"`
	Response []PostmanResponse `json:"response,omitempty"`
}

type PostmanRequest struct {
	Method      string          `json:"method"`
	Header      []PostmanHeader `json:"header,omitempty"`
	Body        *PostmanBody    `json:"body,omitempty"`
	URL         PostmanURL      `json:"url"`
	Description string          `json:"description,omitempty"`
}

type PostmanHeader struct {
	Key   string `json:"key"`
	Value string `json:"value"`
	Type  string `json:"type,omitempty"`
}

type PostmanBody struct {
	Mode    string          `json:"mode"`
	Raw     string          `json:"raw,omitempty"`
	Options *PostmanBodyOpt `json:"options,omitempty"`
}

type PostmanBodyOpt struct {
	Raw PostmanRawOpt `json:"raw"`
}

type PostmanRawOpt struct {
	Language string `json:"language"`
}

type PostmanURL struct {
	Raw  string   `json:"raw"`
	Host []string `json:"host,omitempty"`
	Path []string `json:"path,omitempty"`
}

type PostmanResponse struct {
	Name            string          `json:"name"`
	OriginalRequest *PostmanRequest `json:"originalRequest,omitempty"`
	Status          string          `json:"status,omitempty"`
	Code            int             `json:"code"`
	Header          []PostmanHeader `json:"header,omitempty"`
	Body            string          `json:"body,omitempty"`
	PreviewLanguage string          `json:"_postman_previewlanguage,omitempty"`
}

// methodOrder ensures deterministic ordering of methods within a path.
var methodOrder = map[string]int{
	"get": 0, "post": 1, "put": 2, "patch": 3, "delete": 4, "head": 5, "options": 6,
}

// ToPostman converts an OpenAPI spec into a Postman Collection v2.1.0.
// Request bodies are populated from the operation's response examples
// (examples[].request) when available, so imported requests carry realistic
// values instead of an empty schema-generated body.
func ToPostman(spec *OpenAPISpec) *PostmanCollection {
	baseURL := "http://localhost"
	if len(spec.Servers) > 0 && spec.Servers[0].URL != "" {
		baseURL = strings.TrimRight(spec.Servers[0].URL, "/")
	}

	col := &PostmanCollection{
		Info: PostmanInfo{
			Name:        firstNonEmpty(spec.Info.Title, "API Collection"),
			Description: spec.Info.Description,
			Schema:      postmanSchemaURL,
		},
		Variable: []PostmanVariable{
			{Key: "baseUrl", Value: baseURL, Type: "string"},
		},
	}

	// Group requests into folders by tag.
	folders := map[string]*PostmanItem{}
	var folderOrder []string
	var untagged []PostmanItem

	// Deterministic path ordering.
	paths := make([]string, 0, len(spec.Paths))
	for p := range spec.Paths {
		paths = append(paths, p)
	}
	sort.Strings(paths)

	for _, path := range paths {
		methods := spec.Paths[path]

		// Deterministic method ordering.
		methodKeys := make([]string, 0, len(methods))
		for m := range methods {
			methodKeys = append(methodKeys, m)
		}
		sort.Slice(methodKeys, func(i, j int) bool {
			return methodOrder[strings.ToLower(methodKeys[i])] < methodOrder[strings.ToLower(methodKeys[j])]
		})

		for _, method := range methodKeys {
			op := methods[method]
			// Skip internal/empty operations (e.g. docs UI, health with no metadata).
			if isEmptyOperation(op) {
				continue
			}
			item := buildItem(path, method, op, spec)

			tag := "default"
			if len(op.Tags) > 0 && op.Tags[0] != "" {
				tag = op.Tags[0]
			} else {
				untagged = append(untagged, item)
				continue
			}

			f, ok := folders[tag]
			if !ok {
				f = &PostmanItem{Name: tag}
				folders[tag] = f
				folderOrder = append(folderOrder, tag)
			}
			f.Item = append(f.Item, item)
		}
	}

	sort.Strings(folderOrder)
	for _, tag := range folderOrder {
		col.Item = append(col.Item, *folders[tag])
	}
	col.Item = append(col.Item, untagged...)

	return col
}

func buildItem(path, method string, op Operation, spec *OpenAPISpec) PostmanItem {
	upperMethod := strings.ToUpper(method)
	name := op.Summary
	if name == "" {
		name = fmt.Sprintf("%s %s", upperMethod, path)
	}

	req := &PostmanRequest{
		Method:      upperMethod,
		URL:         buildURL(path),
		Description: op.Description,
	}

	// Non-body params -> headers / query are represented minimally.
	for _, p := range op.Parameters {
		if p.In == "header" {
			req.Header = append(req.Header, PostmanHeader{Key: p.Name, Value: "", Type: "text"})
		}
	}

	// Determine request body.
	if op.RequestBody != nil {
		mediaType, contentType := primaryMediaType(op.RequestBody.Content)
		bodyVal, found := exampleRequestBody(op)
		if found {
			req.Body = jsonRawBody(bodyVal)
			ensureContentType(req, "application/json")
		} else if mediaType.Schema.Ref != "" || mediaType.Schema.Type != "" {
			generated := generateBodyFromSchema(mediaType.Schema, spec, map[string]bool{})
			req.Body = jsonRawBody(generated)
			if contentType == "" {
				contentType = "application/json"
			}
			ensureContentType(req, contentType)
		}
	}

	item := PostmanItem{Name: name, Request: req}

	// Attach saved response examples so Postman shows example responses.
	item.Response = buildResponses(op, req)

	return item
}

// exampleRequestBody returns the first available example request body for an
// operation, preferring success (2xx) status codes.
func exampleRequestBody(op Operation) (interface{}, bool) {
	codes := make([]string, 0, len(op.Responses))
	for c := range op.Responses {
		codes = append(codes, c)
	}
	sort.Strings(codes)

	// Pass 1: 2xx codes.
	for _, c := range codes {
		if strings.HasPrefix(c, "2") {
			for _, ex := range op.Responses[c].Examples {
				if ex.Request != nil {
					return ex.Request, true
				}
			}
		}
	}
	// Pass 2: any code.
	for _, c := range codes {
		for _, ex := range op.Responses[c].Examples {
			if ex.Request != nil {
				return ex.Request, true
			}
		}
	}
	return nil, false
}

func buildResponses(op Operation, req *PostmanRequest) []PostmanResponse {
	var out []PostmanResponse
	codes := make([]string, 0, len(op.Responses))
	for c := range op.Responses {
		codes = append(codes, c)
	}
	sort.Strings(codes)

	for _, c := range codes {
		resp := op.Responses[c]
		code := atoiSafe(c)
		for _, ex := range resp.Examples {
			if ex.Response == nil {
				continue
			}
			name := ex.Name
			if name == "" {
				name = fmt.Sprintf("%s - %s", c, resp.Description)
			}
			pr := PostmanResponse{
				Name:            name,
				Status:          resp.Description,
				Code:            code,
				Body:            marshalIndent(ex.Response),
				PreviewLanguage: "json",
				Header:          []PostmanHeader{{Key: "Content-Type", Value: "application/json"}},
			}
			// Bind the example response to a request carrying the matching example body.
			orig := cloneRequest(req)
			if ex.Request != nil {
				orig.Body = jsonRawBody(ex.Request)
			}
			pr.OriginalRequest = orig
			out = append(out, pr)
		}
	}
	return out
}

func buildURL(path string) PostmanURL {
	trimmed := strings.TrimPrefix(path, "/")
	segments := []string{}
	if trimmed != "" {
		for _, s := range strings.Split(trimmed, "/") {
			segments = append(segments, s)
		}
	}
	return PostmanURL{
		Raw:  "{{baseUrl}}/" + trimmed,
		Host: []string{"{{baseUrl}}"},
		Path: segments,
	}
}

func jsonRawBody(v interface{}) *PostmanBody {
	return &PostmanBody{
		Mode:    "raw",
		Raw:     marshalIndent(v),
		Options: &PostmanBodyOpt{Raw: PostmanRawOpt{Language: "json"}},
	}
}

func ensureContentType(req *PostmanRequest, ct string) {
	for _, h := range req.Header {
		if strings.EqualFold(h.Key, "Content-Type") {
			return
		}
	}
	req.Header = append(req.Header, PostmanHeader{Key: "Content-Type", Value: ct, Type: "text"})
}

// primaryMediaType returns the preferred media type (application/json first).
func primaryMediaType(content map[string]MediaType) (MediaType, string) {
	if mt, ok := content["application/json"]; ok {
		return mt, "application/json"
	}
	// Deterministic fallback: pick the lexicographically first content type.
	keys := make([]string, 0, len(content))
	for k := range content {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	if len(keys) > 0 {
		return content[keys[0]], keys[0]
	}
	return MediaType{}, ""
}

// generateBodyFromSchema produces a placeholder JSON value from a schema,
// resolving $ref against the spec components. Used only when no example exists.
func generateBodyFromSchema(s Schema, spec *OpenAPISpec, seen map[string]bool) interface{} {
	if s.Example != nil {
		return s.Example
	}
	if s.Ref != "" {
		name := refName(s.Ref)
		if name == "" || seen[name] {
			return map[string]interface{}{}
		}
		seen[name] = true
		if resolved, ok := resolveSchema(spec, name); ok {
			return generateBodyFromSchema(resolved, spec, seen)
		}
		return map[string]interface{}{}
	}

	switch s.Type {
	case "object", "":
		obj := map[string]interface{}{}
		for propName, prop := range s.Properties {
			obj[propName] = generateBodyFromSchema(prop, spec, cloneSeen(seen))
		}
		return obj
	case "array":
		if s.Items != nil {
			return []interface{}{generateBodyFromSchema(*s.Items, spec, cloneSeen(seen))}
		}
		return []interface{}{}
	case "string":
		if len(s.Enum) > 0 {
			return s.Enum[0]
		}
		return ""
	case "integer":
		return 0
	case "number":
		return 0
	case "boolean":
		return false
	default:
		return nil
	}
}

// Write helpers -------------------------------------------------------------

// WritePostman marshals a Postman collection to a file.
func WritePostman(filename string, col *PostmanCollection) error {
	data, err := json.MarshalIndent(col, "", "  ")
	if err != nil {
		return fmt.Errorf("marshal postman: %w", err)
	}
	if err := os.WriteFile(filename, data, 0644); err != nil {
		return fmt.Errorf("write postman: %w", err)
	}
	fmt.Printf("Generated %s\n", filename)
	return nil
}

// LoadSpec reads an OpenAPI spec JSON file into an OpenAPISpec.
func LoadSpec(filename string) (*OpenAPISpec, error) {
	data, err := os.ReadFile(filename)
	if err != nil {
		return nil, fmt.Errorf("read spec: %w", err)
	}
	var spec OpenAPISpec
	if err := json.Unmarshal(data, &spec); err != nil {
		return nil, fmt.Errorf("parse spec: %w", err)
	}
	return &spec, nil
}

// small utilities -----------------------------------------------------------

func isEmptyOperation(op Operation) bool {
	return op.Summary == "" && op.Description == "" && len(op.Tags) == 0 &&
		op.RequestBody == nil && len(op.Responses) == 0 && len(op.Parameters) == 0
}

func refName(ref string) string {
	// Supports "#/components/schemas/Name" and bare "pkg.Name".
	if i := strings.LastIndex(ref, "/"); i >= 0 {
		return ref[i+1:]
	}
	return ref
}

// resolveSchema looks up a component schema by name, tolerating a package
// prefix (e.g. "dto.GetAccountRequest" vs component key "GetAccountRequest").
func resolveSchema(spec *OpenAPISpec, name string) (Schema, bool) {
	if s, ok := spec.Components.Schemas[name]; ok {
		return s, true
	}
	if i := strings.LastIndex(name, "."); i >= 0 {
		if s, ok := spec.Components.Schemas[name[i+1:]]; ok {
			return s, true
		}
	}
	return Schema{}, false
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if v != "" {
			return v
		}
	}
	return ""
}

func marshalIndent(v interface{}) string {
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return ""
	}
	return string(b)
}

func atoiSafe(s string) int {
	n := 0
	for _, r := range s {
		if r < '0' || r > '9' {
			return n
		}
		n = n*10 + int(r-'0')
	}
	return n
}

func cloneRequest(req *PostmanRequest) *PostmanRequest {
	if req == nil {
		return nil
	}
	cp := *req
	if req.Header != nil {
		cp.Header = append([]PostmanHeader(nil), req.Header...)
	}
	return &cp
}

func cloneSeen(seen map[string]bool) map[string]bool {
	cp := make(map[string]bool, len(seen))
	for k, v := range seen {
		cp[k] = v
	}
	return cp
}
