package config

import (
	"embed"
	"fmt"
	"io/fs"
	"os"
	"path"
	"sort"
	"strings"

	"github.com/santhosh-tekuri/jsonschema/v6"

	"github.com/bassemZohdy/policy-manager/spec"
)

//go:embed profiles/*.yaml
var builtinProfiles embed.FS

//go:embed profile.schema.json
var profileSchemaJSON []byte

// Profile is a purpose preset that pre-fills a new policy (FR-7.7).
type Profile struct {
	ID            string           `json:"id"`
	Name          string           `json:"name"`
	Description   string           `json:"description"`
	Template      map[string]any   `json:"template"`
	AuthorMustSet []map[string]any `json:"authorMustSet,omitempty"`
	BuiltIn       bool             `json:"builtIn"`
}

// LoadProfiles returns the built-in profiles plus every *.yaml file in dir
// (studio.profiles.dir; empty means built-ins only), sorted by id. A file
// with the id of a built-in profile replaces it. Profiles are discovered
// from files alone, so a new profile needs no code change.
func LoadProfiles(dir string) ([]Profile, error) {
	builtin, err := fs.Sub(builtinProfiles, "profiles")
	if err != nil {
		return nil, err
	}
	byID := map[string]Profile{}
	if err := loadProfileDir(builtin, true, byID); err != nil {
		return nil, err
	}
	if dir != "" {
		if err := loadProfileDir(os.DirFS(dir), false, byID); err != nil {
			return nil, fmt.Errorf("profiles directory %s: %w", dir, err)
		}
	}
	out := make([]Profile, 0, len(byID))
	for _, p := range byID {
		out = append(out, p)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out, nil
}

func loadProfileDir(fsys fs.FS, builtIn bool, into map[string]Profile) error {
	doc, err := spec.Decode("profile.schema.json", profileSchemaJSON)
	if err != nil {
		return err
	}
	c := jsonschema.NewCompiler()
	const url = "https://github.com/bassemZohdy/policy-manager/config/profile.schema.json"
	if err := c.AddResource(url, doc); err != nil {
		return err
	}
	profileSchema, err := c.Compile(url)
	if err != nil {
		return err
	}
	policySchema, err := spec.Schema(spec.PolicySchema)
	if err != nil {
		return err
	}
	entries, err := fs.ReadDir(fsys, ".")
	if err != nil {
		return err
	}
	seen := map[string]string{}
	for _, e := range entries {
		ext := path.Ext(e.Name())
		if e.IsDir() || (ext != ".yaml" && ext != ".yml") {
			continue
		}
		raw, err := fs.ReadFile(fsys, e.Name())
		if err != nil {
			return err
		}
		v, err := spec.Decode(e.Name(), raw)
		if err != nil {
			return err
		}
		if err := profileSchema.Validate(v); err != nil {
			return fmt.Errorf("profile %s: %w", e.Name(), err)
		}
		m := v.(map[string]any)
		p := Profile{ID: m["id"].(string), Name: m["name"].(string), Description: m["description"].(string), BuiltIn: builtIn}
		p.Template = m["template"].(map[string]any)
		if list, ok := m["authorMustSet"].([]any); ok {
			for _, item := range list {
				p.AuthorMustSet = append(p.AuthorMustSet, item.(map[string]any))
			}
		}
		if other, dup := seen[p.ID]; dup {
			return fmt.Errorf("profiles %s and %s both have the id %q", other, e.Name(), p.ID)
		}
		seen[p.ID] = e.Name()
		// The template, with an id and the examples of the open fields,
		// must be a valid policy, and must not pre-fill an open field.
		filled := map[string]any{"id": "example"}
		for k, val := range p.Template {
			filled[k] = val
		}
		for _, f := range p.AuthorMustSet {
			field := f["field"].(string)
			if _, set := p.Template[field]; set {
				return fmt.Errorf("profile %s: %s is in authorMustSet and in the template", e.Name(), field)
			}
			filled[field] = f["example"]
		}
		if err := policySchema.Validate(filled); err != nil {
			return fmt.Errorf("profile %s: the template is not a valid policy: %s", e.Name(), strings.ReplaceAll(err.Error(), "\n", " "))
		}
		into[p.ID] = p
	}
	return nil
}
