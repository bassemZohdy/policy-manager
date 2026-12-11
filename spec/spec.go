// Package spec holds the published contracts of the platform (policy schema,
// output contract, API descriptions, conformance vectors) and exposes them to
// Go code, so Core, Verdict and Studio validate against the same bytes that
// CI checks.
package spec

import (
	"bytes"
	"embed"
	"encoding/json"
	"fmt"
	"io/fs"
	"path"
	"strings"
	"sync"

	"github.com/santhosh-tekuri/jsonschema/v6"
	"go.yaml.in/yaml/v3"
)

// Files is every contract file under spec/.
//
//go:embed *.json *.yaml examples conformance third_party
var Files embed.FS

const schemaBase = "https://github.com/bassemZohdy/policy-manager/spec/"

// Schema names accepted by Schema.
const (
	PolicySchema  = "policy.schema.json"
	OutputSchema  = "output.schema.json"
	RequestSchema = "decide-request.schema.json"
	ErrorSchema   = "error.schema.json"
	// The batch envelope (FR-4.6).
	BatchRequestSchema  = "decide-batch-request.schema.json"
	BatchResponseSchema = "decide-batch-response.schema.json"
	VectorSchema        = "conformance/vector.schema.json"
	LanguageSchema      = "conformance/language-vector.schema.json"
	// Saved test cases of a policy (FR-2.7).
	TestCasesSchema = "test-cases.schema.json"
)

var (
	compileOnce sync.Once
	compiler    *jsonschema.Compiler
	compileErr  error
	schemaMu    sync.Mutex
	schemas     = map[string]*jsonschema.Schema{}
)

func initCompiler() {
	compiler = jsonschema.NewCompiler()
	compileErr = fs.WalkDir(Files, ".", func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		// JSON Schemas, and the OpenAPI documents whose schemas and
		// examples are checked against each other.
		if !strings.HasSuffix(p, ".schema.json") && !strings.HasSuffix(p, ".schema.yaml") && !strings.HasSuffix(p, ".openapi.yaml") {
			return nil
		}
		doc, err := ReadDoc(p)
		if err != nil {
			return err
		}
		return compiler.AddResource(schemaBase+p, doc)
	})
}

// Schema returns the compiled JSON Schema with the given name, for example
// PolicySchema. Schemas reference each other by relative $ref.
func Schema(name string) (*jsonschema.Schema, error) {
	compileOnce.Do(initCompiler)
	if compileErr != nil {
		return nil, compileErr
	}
	schemaMu.Lock()
	defer schemaMu.Unlock()
	if s, ok := schemas[name]; ok {
		return s, nil
	}
	s, err := compiler.Compile(schemaBase + name)
	if err != nil {
		return nil, err
	}
	schemas[name] = s
	return s, nil
}

// Decode parses a JSON or YAML document into plain JSON values (map, slice,
// string, json.Number, bool, nil). YAML is converted through JSON so both
// formats produce identical values. name selects the format by extension.
func Decode(name string, raw []byte) (any, error) {
	switch path.Ext(name) {
	case ".yaml", ".yml":
		var y any
		if err := yaml.Unmarshal(raw, &y); err != nil {
			return nil, fmt.Errorf("%s: %w", name, err)
		}
		j, err := json.Marshal(y)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", name, err)
		}
		raw = j
	}
	v, err := jsonschema.UnmarshalJSON(bytes.NewReader(raw))
	if err != nil {
		return nil, fmt.Errorf("%s: %w", name, err)
	}
	return v, nil
}

// ReadDoc reads and decodes one embedded contract file.
func ReadDoc(name string) (any, error) {
	raw, err := Files.ReadFile(name)
	if err != nil {
		return nil, err
	}
	return Decode(name, raw)
}
