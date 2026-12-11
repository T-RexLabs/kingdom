package schemas

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"

	"github.com/santhosh-tekuri/jsonschema/v6"

	schemacontract "kingdom/contracts/schemas"
)

type Descriptor struct {
	Name     string
	FileName string
	Version  string
}

var Required = []Descriptor{
	{Name: "workflow", FileName: "workflow.schema.json", Version: "v1"},
	{Name: "event_v1", FileName: "event_v1.schema.json", Version: "v1"},
	{Name: "retry_policy", FileName: "retry_policy.schema.json", Version: "v1"},
	{Name: "worker_output", FileName: "worker_output.schema.json", Version: "v1"},
}

type Set struct {
	schemas map[string]*jsonschema.Schema
}

// Load compiles the schemas in Required from the copies built into kd.
func Load() (*Set, error) {
	return LoadFS(schemacontract.Files)
}

// LoadFS compiles the schemas in Required from the schema files at the root
// of fsys.
func LoadFS(fsys fs.FS) (*Set, error) {
	compiler, err := newCompiler(fsys)
	if err != nil {
		return nil, err
	}

	schemas := make(map[string]*jsonschema.Schema, len(Required))
	for _, descriptor := range Required {
		schema, err := compiler.Compile(baseURL + descriptor.FileName)
		if err != nil {
			return nil, fmt.Errorf("compile schema %q (%s): %w", descriptor.Name, descriptor.FileName, err)
		}
		schemas[descriptor.Name] = schema
	}

	return &Set{schemas: schemas}, nil
}

// Compile compiles one schema built into kd, named by its file name.
func Compile(fileName string) (*jsonschema.Schema, error) {
	compiler, err := newCompiler(schemacontract.Files)
	if err != nil {
		return nil, err
	}
	schema, err := compiler.Compile(baseURL + fileName)
	if err != nil {
		return nil, fmt.Errorf("compile schema %s: %w", fileName, err)
	}
	return schema, nil
}

// baseURL is the folder of every schema's $id, so a schema may refer to
// another by its file name.
const baseURL = "https://kingdom.local/contracts/schemas/"

// newCompiler returns a compiler that knows every schema file at the root
// of fsys.
func newCompiler(fsys fs.FS) (*jsonschema.Compiler, error) {
	entries, err := fs.ReadDir(fsys, ".")
	if err != nil {
		return nil, fmt.Errorf("list schemas: %w", err)
	}

	compiler := jsonschema.NewCompiler()
	for _, entry := range entries {
		raw, err := fs.ReadFile(fsys, entry.Name())
		if err != nil {
			return nil, fmt.Errorf("read schema %s: %w", entry.Name(), err)
		}
		doc, err := jsonschema.UnmarshalJSON(bytes.NewReader(raw))
		if err != nil {
			return nil, fmt.Errorf("decode schema %s: %w", entry.Name(), err)
		}
		if err := compiler.AddResource(baseURL+entry.Name(), doc); err != nil {
			return nil, fmt.Errorf("add schema %s: %w", entry.Name(), err)
		}
	}
	return compiler, nil
}

func (s *Set) ValidateJSONBytes(schemaName string, raw []byte) error {
	schema, ok := s.schemas[schemaName]
	if !ok {
		return fmt.Errorf("schema %q is not loaded", schemaName)
	}

	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()

	var value any
	if err := decoder.Decode(&value); err != nil {
		return fmt.Errorf("decode JSON for %q: %w", schemaName, err)
	}

	if err := decoder.Decode(new(struct{})); !errors.Is(err, io.EOF) {
		return fmt.Errorf("decode JSON for %q: multiple top-level values", schemaName)
	}

	if err := schema.Validate(value); err != nil {
		return fmt.Errorf("validate %q: %w", schemaName, err)
	}

	return nil
}
