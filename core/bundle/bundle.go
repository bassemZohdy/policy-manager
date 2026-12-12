// Package bundle builds and loads bundles (ADR-005, ADR-012): immutable,
// content-addressed archives holding the published policies of one
// environment. A bundle is identified by the SHA-256 of its bytes, and
// building the same inputs twice gives the same bytes.
//
// Layout: a gzip-wrapped tar with
//
//	manifest.json                  schema version, environment, sequence, entries with hashes
//	policies/<id>@<version>.json   the normalized policy document
//
// Entries are sorted, timestamps and owners are zero, and JSON is written
// with sorted keys. The gzip layer uses stored (uncompressed) blocks: its
// output then does not depend on the compressor implementation, which may
// change between toolchain versions and would change the hash.
package bundle

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"sort"
	"strings"
	"time"

	"github.com/bassemZohdy/policy-manager/core"
	"github.com/bassemZohdy/policy-manager/core/engine"
)

// Manifest schema versions. Version 2 adds the sequence (ADR-022); a
// bundle without a sequence is written as version 1, byte for byte as
// before. This package reads both.
const (
	SchemaVersion          = 1
	SchemaVersionSequenced = 2
)

// Manifest is manifest.json.
type Manifest struct {
	SchemaVersion int    `json:"schemaVersion"`
	Environment   string `json:"environment"`
	// Sequence orders the bundles of one environment: a later bundle has
	// a higher one. It is part of the signed bytes, so a runtime that
	// verifies signatures can refuse a bundle older than the one it has
	// (ADR-022). Zero means the builder assigned none.
	Sequence int64   `json:"sequence,omitempty"`
	Policies []Entry `json:"policies"`
}

// Entry describes one policy file of a bundle.
type Entry struct {
	ID       string `json:"id"`
	Version  int    `json:"version"`
	Language string `json:"language"`
	File     string `json:"file"`
	SHA256   string `json:"sha256"`
}

// Hash returns the identity of bundle bytes: "sha256:" and the hex digest.
func Hash(raw []byte) string {
	sum := sha256.Sum256(raw)
	return "sha256:" + hex.EncodeToString(sum[:])
}

func canonicalJSON(v any) ([]byte, error) {
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return nil, err
	}
	return b.Bytes(), nil
}

// Build writes a bundle from published policy documents. Each document
// must carry its id and version. The order of policies does not matter.
// It returns the bundle bytes and their hash.
func Build(environment string, policies []map[string]any) ([]byte, string, error) {
	return BuildSequenced(environment, 0, policies)
}

// BuildSequenced is Build for a bundle that takes a place in the order of
// its environment's bundles. sequence 0 assigns none.
func BuildSequenced(environment string, sequence int64, policies []map[string]any) ([]byte, string, error) {
	if sequence < 0 {
		return nil, "", fmt.Errorf("bundle: sequence %d is negative", sequence)
	}
	type file struct {
		name string
		data []byte
	}
	var files []file
	manifest := Manifest{SchemaVersion: SchemaVersion, Environment: environment, Sequence: sequence, Policies: []Entry{}}
	if sequence > 0 {
		manifest.SchemaVersion = SchemaVersionSequenced
	}
	seen := map[string]bool{}
	for _, doc := range policies {
		id, _ := doc["id"].(string)
		version := intOf(doc["version"])
		if id == "" || version < 1 {
			return nil, "", fmt.Errorf("bundle: every policy needs an id and a version (got id %q, version %d)", id, version)
		}
		name := fmt.Sprintf("policies/%s@%d.json", id, version)
		if seen[name] {
			return nil, "", fmt.Errorf("bundle: %s@%d is listed twice", id, version)
		}
		seen[name] = true
		data, err := canonicalJSON(doc)
		if err != nil {
			return nil, "", fmt.Errorf("bundle: %s: %w", name, err)
		}
		sum := sha256.Sum256(data)
		language, _ := doc["language"].(string)
		manifest.Policies = append(manifest.Policies, Entry{ID: id, Version: version, Language: language, File: name, SHA256: hex.EncodeToString(sum[:])})
		files = append(files, file{name, data})
	}
	sort.Slice(manifest.Policies, func(i, j int) bool {
		a, b := manifest.Policies[i], manifest.Policies[j]
		if a.ID != b.ID {
			return a.ID < b.ID
		}
		return a.Version < b.Version
	})
	sort.Slice(files, func(i, j int) bool { return files[i].name < files[j].name })
	manifestJSON, err := canonicalJSON(manifest)
	if err != nil {
		return nil, "", err
	}
	files = append([]file{{"manifest.json", manifestJSON}}, files...)

	var out bytes.Buffer
	gz, err := gzip.NewWriterLevel(&out, gzip.NoCompression)
	if err != nil {
		return nil, "", err
	}
	tw := tar.NewWriter(gz)
	for _, f := range files {
		hdr := &tar.Header{Name: f.name, Mode: 0o644, Size: int64(len(f.data)), ModTime: time.Unix(0, 0), Typeflag: tar.TypeReg, Format: tar.FormatUSTAR}
		if err := tw.WriteHeader(hdr); err != nil {
			return nil, "", fmt.Errorf("bundle: %s: %w", f.name, err)
		}
		if _, err := tw.Write(f.data); err != nil {
			return nil, "", err
		}
	}
	if err := tw.Close(); err != nil {
		return nil, "", err
	}
	if err := gz.Close(); err != nil {
		return nil, "", err
	}
	raw := out.Bytes()
	return raw, Hash(raw), nil
}

func intOf(v any) int {
	switch x := v.(type) {
	case json.Number:
		i, _ := x.Int64()
		return int(i)
	case float64:
		return int(x)
	case int:
		return x
	case int64:
		return int(x)
	}
	return 0
}

// Loaded is a bundle that passed every check and is ready to serve.
type Loaded struct {
	Hash        string
	Environment string
	Sequence    int64 // 0: the bundle has none
	Manifest    Manifest
	// policies by id, then by version
	policies map[string]map[int]*core.Policy
	active   map[string]int
	shadows  map[string][]*core.Policy
	count    int
}

// Policy returns one policy. version 0 asks for the active version, which
// is the highest version of that id in the bundle. found says whether the
// id exists at all, so a caller can tell an unknown policy from an unknown
// version.
func (l *Loaded) Policy(id string, version int) (p *core.Policy, found bool) {
	versions, ok := l.policies[id]
	if !ok {
		return nil, false
	}
	if version == 0 {
		version = l.active[id]
	}
	return versions[version], true
}

// Shadows returns the shadow versions of a policy that run next to its
// answering version: every other version in mode shadow, in ascending
// order. A policy whose versions are all shadow has an answering version
// (the highest), which gives no verdict, and no others next to it.
func (l *Loaded) Shadows(id string) []*core.Policy { return l.shadows[id] }

// Count is the number of policy versions in the bundle.
func (l *Loaded) Count() int { return l.count }

// LoadOptions are the safety limits of loading (ADR-007).
type LoadOptions struct {
	// MaxBytes bounds the unpacked size. 0 means 64 MiB.
	MaxBytes int64
	// Compile limits, passed to core.Compile.
	Compile core.Options
}

var errTooLarge = errors.New("too large")

type limitReader struct {
	r    io.Reader
	left int64
}

func (l *limitReader) Read(p []byte) (int, error) {
	if l.left <= 0 {
		return 0, errTooLarge
	}
	if int64(len(p)) > l.left {
		p = p[:l.left]
	}
	n, err := l.r.Read(p)
	l.left -= int64(n)
	return n, err
}

// Load checks a bundle completely and compiles its policies. Any problem
// rejects the whole bundle: a truncated or tampered archive, a missing or
// extra file, a hash that does not match the manifest, an invalid policy,
// or a policy whose language no engine supports (FR-6.11). The caller keeps
// its current bundle when Load fails; nothing is partially applied.
func Load(raw []byte, engines engine.Resolver, opts LoadOptions) (*Loaded, error) {
	if opts.MaxBytes <= 0 {
		opts.MaxBytes = 64 << 20
	}
	gz, err := gzip.NewReader(bytes.NewReader(raw))
	if err != nil {
		return nil, fmt.Errorf("bundle: not a gzip archive: %w", err)
	}
	// The limit covers the unpacked stream including tar headers.
	limited := &limitReader{r: gz, left: opts.MaxBytes + 2048}
	tr := tar.NewReader(limited)
	files := map[string][]byte{}
	var total int64
	for {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if errors.Is(err, errTooLarge) {
			return nil, fmt.Errorf("bundle: larger than the limit of %d bytes", opts.MaxBytes)
		}
		if err != nil {
			return nil, fmt.Errorf("bundle: corrupt archive: %w", err)
		}
		if hdr.Typeflag != tar.TypeReg {
			return nil, fmt.Errorf("bundle: %s is not a regular file", hdr.Name)
		}
		if _, dup := files[hdr.Name]; dup {
			return nil, fmt.Errorf("bundle: %s appears twice", hdr.Name)
		}
		total += hdr.Size
		if total > opts.MaxBytes {
			return nil, fmt.Errorf("bundle: larger than the limit of %d bytes", opts.MaxBytes)
		}
		data, err := io.ReadAll(tr)
		if errors.Is(err, errTooLarge) {
			return nil, fmt.Errorf("bundle: larger than the limit of %d bytes", opts.MaxBytes)
		}
		if err != nil {
			return nil, fmt.Errorf("bundle: corrupt archive: %w", err)
		}
		files[hdr.Name] = data
	}
	// Drain the gzip stream so its checksum is verified. What follows the
	// archive counts against the same limit: unpacking is never unbounded.
	if _, err := io.Copy(io.Discard, limited); err != nil {
		if errors.Is(err, errTooLarge) {
			return nil, fmt.Errorf("bundle: larger than the limit of %d bytes", opts.MaxBytes)
		}
		return nil, fmt.Errorf("bundle: corrupt archive: %w", err)
	}

	manifestJSON, ok := files["manifest.json"]
	if !ok {
		return nil, errors.New("bundle: manifest.json is missing")
	}
	var m Manifest
	dec := json.NewDecoder(bytes.NewReader(manifestJSON))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&m); err != nil {
		return nil, fmt.Errorf("bundle: manifest.json: %w", err)
	}
	if m.SchemaVersion != SchemaVersion && m.SchemaVersion != SchemaVersionSequenced {
		return nil, fmt.Errorf("bundle: manifest schema version %d is not supported (this build reads versions %d and %d)", m.SchemaVersion, SchemaVersion, SchemaVersionSequenced)
	}
	if m.Sequence < 0 || (m.Sequence > 0) != (m.SchemaVersion == SchemaVersionSequenced) {
		return nil, fmt.Errorf("bundle: manifest schema version %d with sequence %d", m.SchemaVersion, m.Sequence)
	}
	if len(files) != len(m.Policies)+1 {
		return nil, fmt.Errorf("bundle: the archive has %d policy files, the manifest lists %d", len(files)-1, len(m.Policies))
	}
	l := &Loaded{Hash: Hash(raw), Environment: m.Environment, Sequence: m.Sequence, Manifest: m, policies: map[string]map[int]*core.Policy{}, active: map[string]int{}, shadows: map[string][]*core.Policy{}}
	// Read every document first: a policy may refer to another one, and
	// the reference stands for the version that answers in this bundle.
	type entry struct {
		Entry
		doc map[string]any
	}
	var entries []entry
	answering := map[string]map[string]any{}
	for _, e := range m.Policies {
		data, ok := files[e.File]
		if !ok {
			return nil, fmt.Errorf("bundle: %s is listed in the manifest but missing", e.File)
		}
		if e.File != fmt.Sprintf("policies/%s@%d.json", e.ID, e.Version) {
			return nil, fmt.Errorf("bundle: manifest entry %s@%d names the file %s", e.ID, e.Version, e.File)
		}
		sum := sha256.Sum256(data)
		if hex.EncodeToString(sum[:]) != e.SHA256 {
			return nil, fmt.Errorf("bundle: %s does not match its hash in the manifest", e.File)
		}
		doc, err := core.ParseDocument(e.File, data)
		if err != nil {
			return nil, fmt.Errorf("bundle: %w", err)
		}
		entries = append(entries, entry{e, doc})
		if cur, ok := answering[e.ID]; !ok || answers(doc, cur) {
			answering[e.ID] = doc
		}
	}
	linker := &core.Linker{Engines: engines, Options: opts.Compile, Lookup: func(id string) (map[string]any, error) { return answering[id], nil }}
	var problems []string
	for _, e := range entries {
		p, issues := linker.Compile(e.doc)
		if issues.HasErrors() {
			problems = append(problems, fmt.Sprintf("%s@%d: %s", e.ID, e.Version, issues.Error()))
			continue
		}
		if p.ID != e.ID || p.Version != e.Version {
			return nil, fmt.Errorf("bundle: %s holds %s@%d", e.File, p.ID, p.Version)
		}
		if l.policies[p.ID] == nil {
			l.policies[p.ID] = map[int]*core.Policy{}
		}
		l.policies[p.ID][p.Version] = p
		l.count++
	}
	if len(problems) > 0 {
		return nil, fmt.Errorf("bundle: rejected, %d invalid policies: %s", len(problems), strings.Join(problems, " | "))
	}
	// The version that answers for a policy is its highest version that is
	// not in shadow mode. Its shadow versions are evaluated next to it,
	// whatever their numbers: which versions are in a bundle is the
	// builder's choice. A policy that has only shadow versions is answered by the
	// highest, which gives no verdict (ADR-023).
	for id, versions := range l.policies {
		answering, highest := 0, 0
		for v, p := range versions {
			highest = max(highest, v)
			if p.Mode != core.ModeShadow {
				answering = max(answering, v)
			}
		}
		if answering == 0 {
			l.active[id] = highest
			continue
		}
		l.active[id] = answering
		for v, p := range versions {
			if v != answering && p.Mode == core.ModeShadow {
				l.shadows[id] = append(l.shadows[id], p)
			}
		}
		sort.Slice(l.shadows[id], func(i, j int) bool { return l.shadows[id][i].Version < l.shadows[id][j].Version })
	}
	return l, nil
}

// answers says whether doc answers for its policy rather than cur: the
// highest version that is not in shadow mode does, and the highest
// version when all are.
func answers(doc, cur map[string]any) bool {
	shadow := func(d map[string]any) bool { return d["mode"] == core.ModeShadow }
	if shadow(doc) != shadow(cur) {
		return shadow(cur)
	}
	return intOf(doc["version"]) > intOf(cur["version"])
}

// Sequence reads the sequence of a bundle from its manifest without
// loading its policies. It is for the builder of the next bundle, which
// trusts its own store; a runtime uses Load.
func Sequence(raw []byte) (int64, error) {
	gz, err := gzip.NewReader(bytes.NewReader(raw))
	if err != nil {
		return 0, fmt.Errorf("bundle: not a gzip archive: %w", err)
	}
	tr := tar.NewReader(gz)
	for {
		hdr, err := tr.Next()
		if err != nil {
			return 0, errors.New("bundle: manifest.json is missing")
		}
		if hdr.Name != "manifest.json" {
			continue
		}
		var m Manifest
		if err := json.NewDecoder(io.LimitReader(tr, 16<<20)).Decode(&m); err != nil {
			return 0, fmt.Errorf("bundle: manifest.json: %w", err)
		}
		return m.Sequence, nil
	}
}
