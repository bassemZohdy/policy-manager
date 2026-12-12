// Package config is the shared configuration loader of Verdict and Studio
// (ADR-007, FR-7.1 to FR-7.7). The option list, defaults, types and secret
// markers all come from config.schema.json, so the loader, the generated
// reference (docs/configuration.md) and the validation cannot drift apart.
//
// Precedence, lowest to highest: built-in defaults, config file, environment
// variables, command-line flags. The effective configuration is validated
// against the schema; anything unknown or invalid is an error, never ignored.
package config

import (
	"bytes"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/url"
	"os"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/santhosh-tekuri/jsonschema/v6"
	"golang.org/x/text/language"
	"golang.org/x/text/message"

	"github.com/bassemZohdy/policy-manager/spec"
)

//go:embed config.schema.json
var schemaJSON []byte

const schemaURL = "https://github.com/bassemZohdy/policy-manager/config/config.schema.json"

// Components that have a section in the configuration.
const (
	Verdict = "verdict"
	Studio  = "studio"
	Mirror  = "mirror"
	// Operator is the Kubernetes operator (FR-6.8).
	Operator = "operator"
)

var components = []string{Verdict, Studio, Mirror, Operator}

func isComponent(key string) bool { return slices.Contains(components, key) }

// Option describes one configuration option, derived from the schema.
type Option struct {
	Path        string // for example verdict.sync.interval
	Component   string
	Type        string // string, integer, boolean, duration or enum
	Enum        []string
	Default     any
	HasDefault  bool
	Required    bool // no default, must be supplied
	Secret      bool
	Reloadable  bool // changes in a running process when the configuration is read again (FR-7.9)
	Phase       int  // 0 when available now, otherwise the phase that brings the feature
	Description string
}

// Env is the environment variable that sets the option (ADR-007):
// PM_ followed by the option path in upper snake case.
func (o Option) Env() string { return EnvName(o.Path) }

// Flag is the command-line flag that sets the option.
func (o Option) Flag() string { return "--" + o.Path }

// EnvName derives the environment variable of an option path. Dots become
// underscores and camelCase words are split: verdict.sync.interval is
// PM_VERDICT_SYNC_INTERVAL, verdict.interfaces.http.maxRequestBytes is
// PM_VERDICT_INTERFACES_HTTP_MAX_REQUEST_BYTES.
func EnvName(path string) string {
	var b strings.Builder
	b.WriteString("PM_")
	for i, r := range path {
		switch {
		case r == '.':
			b.WriteByte('_')
		case unicode.IsUpper(r):
			if i > 0 {
				b.WriteByte('_')
			}
			b.WriteRune(r)
		default:
			b.WriteRune(unicode.ToUpper(r))
		}
	}
	return b.String()
}

var (
	loadOnce   sync.Once
	schemaDoc  map[string]any
	compiled   map[string]*jsonschema.Schema
	allOptions []Option
	schemaErr  error
)

func load() {
	doc, err := spec.Decode("config.schema.json", schemaJSON)
	if err != nil {
		schemaErr = err
		return
	}
	schemaDoc = doc.(map[string]any)
	c := jsonschema.NewCompiler()
	if err := c.AddResource(schemaURL, doc); err != nil {
		schemaErr = err
		return
	}
	compiled = map[string]*jsonschema.Schema{}
	for _, comp := range components {
		s, err := c.Compile(schemaURL + "#/properties/" + comp)
		if err != nil {
			schemaErr = err
			return
		}
		compiled[comp] = s
		collect(comp, comp, schemaDoc["properties"].(map[string]any)[comp].(map[string]any), &allOptions)
	}
	sort.Slice(allOptions, func(i, j int) bool { return allOptions[i].Path < allOptions[j].Path })
	seen := map[string]string{}
	for _, o := range allOptions {
		if prev, dup := seen[o.Env()]; dup {
			schemaErr = fmt.Errorf("options %s and %s derive the same environment variable %s", prev, o.Path, o.Env())
			return
		}
		seen[o.Env()] = o.Path
	}
}

// resolve follows a local $ref and overlays the referring node's own
// keywords (description, default) on the target.
func resolve(node map[string]any) map[string]any {
	ref, ok := node["$ref"].(string)
	if !ok {
		return node
	}
	target := schemaDoc["$defs"].(map[string]any)[strings.TrimPrefix(ref, "#/$defs/")].(map[string]any)
	out := map[string]any{}
	for k, v := range resolve(target) {
		out[k] = v
	}
	for k, v := range node {
		if k != "$ref" {
			out[k] = v
		}
	}
	return out
}

func collect(component, path string, node map[string]any, out *[]Option) {
	refName, _ := node["$ref"].(string)
	node = resolve(node)
	if props, ok := node["properties"].(map[string]any); ok {
		for name, child := range props {
			collect(component, path+"."+name, child.(map[string]any), out)
		}
		return
	}
	o := Option{Path: path, Component: component}
	o.Description, _ = node["description"].(string)
	o.Secret, _ = node["x-secret"].(bool)
	o.Reloadable, _ = node["x-reloadable"].(bool)
	o.Required, _ = node["x-required"].(bool)
	if p, ok := node["x-phase"]; ok {
		n, _ := strconv.Atoi(fmt.Sprint(p))
		o.Phase = n
	}
	if d, ok := node["default"]; ok {
		o.Default, o.HasDefault = d, true
	}
	switch {
	case node["enum"] != nil:
		o.Type = "enum"
		for _, e := range node["enum"].([]any) {
			o.Enum = append(o.Enum, fmt.Sprint(e))
		}
	case strings.HasSuffix(refName, "/duration"):
		o.Type = "duration"
	default:
		o.Type, _ = node["type"].(string)
	}
	*out = append(*out, o)
}

// Options lists every option of every component, sorted by path.
func Options() ([]Option, error) {
	loadOnce.Do(load)
	return allOptions, schemaErr
}

// Config is the validated, effective configuration of one component.
type Config struct {
	component string
	values    map[string]any // option path -> typed value
	options   map[string]Option
	Sources   map[string]string // option path -> default, file, env or flag
	file      string            // the config file that was read, or ""
	reloadState
}

// Source says where configuration comes from. The zero value reads nothing
// but defaults; FromProcess reads the real environment and arguments.
type Source struct {
	File string   // optional config file (YAML or JSON); also set by --config or PM_CONFIG_FILE
	Env  []string // KEY=VALUE pairs
	Args []string // command-line arguments, without the program name
}

// FromProcess is the Source of the running process.
func FromProcess() Source { return Source{Env: os.Environ(), Args: os.Args[1:]} }

// Load builds the effective configuration of a component and validates it.
// Every problem is reported in one error with a clear message (FR-7.2).
func Load(component string, src Source) (*Config, error) {
	opts, err := Options()
	if err != nil {
		return nil, err
	}
	if _, ok := compiled[component]; !ok {
		return nil, fmt.Errorf("unknown component %q", component)
	}
	cfg := &Config{component: component, values: map[string]any{}, options: map[string]Option{}, Sources: map[string]string{}}
	for _, o := range opts {
		if o.Component != component {
			continue
		}
		cfg.options[o.Path] = o
		if o.HasDefault {
			cfg.values[o.Path] = normalize(o.Default)
			cfg.Sources[o.Path] = "default"
		}
	}
	var problems []string
	fail := func(format string, a ...any) { problems = append(problems, fmt.Sprintf(format, a...)) }

	env := map[string]string{}
	for _, kv := range src.Env {
		if k, v, ok := strings.Cut(kv, "="); ok {
			env[k] = v
		}
	}
	flags, flagErr := parseFlags(src.Args)
	if flagErr != nil {
		return nil, flagErr
	}
	file := src.File
	if v, ok := env["PM_CONFIG_FILE"]; ok && v != "" {
		file = v
	}
	if v, ok := flags["config"]; ok {
		file = v
		delete(flags, "config")
	}

	// 2. config file
	cfg.file = file
	if file != "" {
		cfg.loadedStamp = fileStamp(file) // before reading, so a change while starting is seen by ReloadLoop
		raw, err := os.ReadFile(file)
		if err != nil {
			return nil, fmt.Errorf("configuration: cannot read config file: %w", err)
		}
		doc, err := spec.Decode(file, raw)
		if err != nil {
			return nil, fmt.Errorf("configuration: cannot parse config file: %w", err)
		}
		top, ok := doc.(map[string]any)
		if !ok && doc != nil {
			return nil, fmt.Errorf("configuration: %s must be a mapping with the keys verdict, studio, mirror and operator", file)
		}
		for key := range top {
			if !isComponent(key) {
				fail("%s: unknown top-level key %q (expected verdict, studio, mirror or operator)", file, key)
			}
		}
		// The other component's section is not used here, but a file is
		// checked as a whole: a misspelt key there is still reported.
		for key, section := range top {
			if key == component || !isComponent(key) {
				continue
			}
			flat := map[string]any{}
			flatten(key, section, flat)
			for path := range flat {
				if !knownSection(path, opts) {
					fail("%s: unknown option %s", file, path)
				}
			}
		}
		if section, ok := top[component]; ok {
			flat := map[string]any{}
			flatten(component, section, flat)
			for path, v := range flat {
				if _, empty := v.(emptySection); empty {
					if !knownSection(path, opts) {
						fail("%s: unknown option %s", file, path)
					}
					continue
				}
				o, known := cfg.options[path]
				if !known {
					fail("%s: unknown option %s", file, path)
					continue
				}
				tv, err := coerce(o, v)
				if err != nil {
					fail("%s: %s: %v", file, path, err)
					continue
				}
				cfg.values[path], cfg.Sources[path] = tv, "file"
			}
		}
	}

	// 3. environment variables, including NAME_FILE for secrets
	byEnv := map[string]Option{}
	for _, o := range cfg.options {
		byEnv[o.Env()] = o
	}
	prefix := "PM_" + strings.ToUpper(component) + "_"
	names := make([]string, 0, len(env))
	for k := range env {
		names = append(names, k)
	}
	sort.Strings(names)
	allEnv := map[string]bool{"PM_CONFIG_FILE": true}
	for _, o := range opts {
		allEnv[o.Env()] = true
		if o.Secret {
			allEnv[o.Env()+"_FILE"] = true
		}
	}
	for _, name := range names {
		if !strings.HasPrefix(name, prefix) {
			// Every PM_ name is ours: one that matches no option of any
			// component is a mistake, not something to skip (FR-7.2).
			if strings.HasPrefix(name, "PM_") && !allEnv[name] {
				fail("unknown environment variable %s (no such option)", name)
			}
			continue
		}
		value := env[name]
		o, known := byEnv[name]
		if !known {
			base := strings.TrimSuffix(name, "_FILE")
			if so, ok := byEnv[base]; ok && base != name && so.Secret {
				raw, err := os.ReadFile(value)
				if err != nil {
					fail("%s: cannot read secret file: %v", name, err)
					continue
				}
				if _, both := env[base]; both {
					fail("%s and %s are both set; use one", base, name)
					continue
				}
				o, value = so, strings.TrimRight(string(raw), "\r\n")
			} else {
				fail("unknown environment variable %s (no such option)", name)
				continue
			}
		}
		tv, err := parse(o, value)
		if err != nil {
			fail("%s: %v", name, err)
			continue
		}
		cfg.values[o.Path], cfg.Sources[o.Path] = tv, "env"
	}

	// 4. command-line flags
	flagNames := make([]string, 0, len(flags))
	for k := range flags {
		flagNames = append(flagNames, k)
	}
	sort.Strings(flagNames)
	for _, name := range flagNames {
		o, known := cfg.options[name]
		if !known {
			fail("unknown flag --%s (no such option)", name)
			continue
		}
		tv, err := parse(o, flags[name])
		if err != nil {
			fail("--%s: %v", name, err)
			continue
		}
		cfg.values[o.Path], cfg.Sources[o.Path] = tv, "flag"
	}

	if len(problems) == 0 {
		problems = append(problems, cfg.validate()...)
	}
	if len(problems) > 0 {
		sort.Strings(problems)
		return nil, fmt.Errorf("invalid %s configuration:\n  - %s", component, strings.Join(problems, "\n  - "))
	}
	return cfg, nil
}

// validate checks the effective configuration against the schema and turns
// the findings into messages that name options, not schema keywords.
func (c *Config) validate() []string {
	var problems []string
	for path, o := range c.options {
		v, set := c.values[path]
		if o.Required && (!set || v == "") {
			problems = append(problems, fmt.Sprintf("%s is required: set it in the config file, with %s or with %s", path, o.Env(), o.Flag()))
		}
		if o.Phase > 0 && set && v != normalize(o.Default) {
			problems = append(problems, fmt.Sprintf("%s: this feature is not available in this build (planned for Phase %d); leave it at %v", path, o.Phase, o.Default))
		}
	}
	if len(problems) > 0 {
		return problems
	}
	err := compiled[c.component].Validate(c.Tree())
	if err == nil {
		return c.crossChecks()
	}
	var ve *jsonschema.ValidationError
	if !errors.As(err, &ve) {
		return []string{err.Error()}
	}
	seen := map[string]bool{}
	var leaves func(e *jsonschema.ValidationError)
	leaves = func(e *jsonschema.ValidationError) {
		if len(e.Causes) > 0 {
			for _, cause := range e.Causes {
				leaves(cause)
			}
			return
		}
		loc := c.component
		if len(e.InstanceLocation) > 0 {
			loc += "." + strings.Join(e.InstanceLocation, ".")
		}
		msg := c.explain(loc, e)
		if !seen[msg] {
			seen[msg] = true
			problems = append(problems, msg)
		}
	}
	leaves(ve)
	return problems
}

// explain rewrites the schema findings that operators hit most into plain
// instructions (FR-7.2, FR-8.4, FR-8.6).
func (c *Config) explain(loc string, e *jsonschema.ValidationError) string {
	kw := ""
	if n := len(e.ErrorKind.KeywordPath()); n > 0 {
		kw = e.ErrorKind.KeywordPath()[n-1]
	}
	detail := e.ErrorKind.LocalizedString(message.NewPrinter(language.English))
	switch {
	case strings.Contains(detail, "not") && loc == "verdict.interfaces":
		return "verdict.interfaces: no decision interface is enabled; enable verdict.interfaces.http or verdict.interfaces.grpc"
	case strings.Contains(detail, "not") && loc == "studio.interfaces":
		return "studio.interfaces: the API, the UI and the bundle endpoint are all disabled; enable at least one"
	case strings.HasSuffix(loc, ".allowUnauthenticatedNonLoopback"):
		return fmt.Sprintf("%s: authentication mode none on a non-loopback listen address needs an explicit acknowledgment; set it to true, choose an authentication mode, or listen on 127.0.0.1", loc)
	case strings.HasSuffix(loc, ".apiKey") && kw == "minLength":
		return fmt.Sprintf("%s: authentication mode apiKey needs a key of at least 16 characters (%s or %s_FILE)", loc, EnvName(loc), EnvName(loc))
	case loc == "studio.auth.token" && kw == "minLength":
		return fmt.Sprintf("%s: authentication mode token needs a token of at least 16 characters (%s or %s_FILE)", loc, EnvName(loc), EnvName(loc))
	case loc == "studio.registry.databaseUrl" && kw == "minLength":
		return fmt.Sprintf("%s is required when studio.registry.store is postgres (%s or %s_FILE)", loc, EnvName(loc), EnvName(loc))
	case (strings.HasSuffix(loc, ".certFile") || strings.HasSuffix(loc, ".keyFile")) && kw == "minLength":
		return fmt.Sprintf("%s is required when TLS is enabled on this listener", loc)
	}
	return fmt.Sprintf("%s: %s", loc, detail)
}

func normalize(v any) any {
	if n, ok := v.(json.Number); ok {
		if i, err := n.Int64(); err == nil {
			return i
		}
	}
	if f, ok := v.(float64); ok && f == float64(int64(f)) {
		return int64(f)
	}
	if i, ok := v.(int); ok {
		return int64(i)
	}
	return v
}

func flatten(prefix string, v any, out map[string]any) {
	if m, ok := v.(map[string]any); ok {
		if len(m) == 0 {
			out[prefix] = emptySection{}
		}
		for k, child := range m {
			flatten(prefix+"."+k, child, out)
		}
		return
	}
	if v == nil {
		// "log:" with nothing under it.
		out[prefix] = emptySection{}
		return
	}
	out[prefix] = v
}

// emptySection marks a file key with no value or an empty mapping. It sets
// nothing, but its name must still be a known section or option.
type emptySection struct{}

// knownSection reports whether path is an option or a prefix of one.
func knownSection(path string, opts []Option) bool {
	for _, o := range opts {
		if o.Path == path || strings.HasPrefix(o.Path, path+".") {
			return true
		}
	}
	return false
}

// coerce checks a value that came from a file, where types are explicit.
func coerce(o Option, v any) (any, error) {
	v = normalize(v)
	switch o.Type {
	case "boolean":
		if _, ok := v.(bool); !ok {
			return nil, fmt.Errorf("expected true or false, got %v", v)
		}
	case "integer":
		if _, ok := v.(int64); !ok {
			return nil, fmt.Errorf("expected an integer, got %v", v)
		}
	default:
		if _, ok := v.(string); !ok {
			return nil, fmt.Errorf("expected a string, got %v", v)
		}
	}
	return v, nil
}

// parse converts text from an environment variable or a flag.
func parse(o Option, s string) (any, error) {
	switch o.Type {
	case "boolean":
		switch s {
		case "true":
			return true, nil
		case "false":
			return false, nil
		}
		return nil, fmt.Errorf("expected true or false, got %q", s)
	case "integer":
		i, err := strconv.ParseInt(s, 10, 64)
		if err != nil {
			return nil, fmt.Errorf("expected an integer, got %q", s)
		}
		return i, nil
	}
	return s, nil
}

func parseFlags(args []string) (map[string]string, error) {
	out := map[string]string{}
	for i := 0; i < len(args); i++ {
		a := args[i]
		if !strings.HasPrefix(a, "--") || len(a) == 2 {
			return nil, fmt.Errorf("invalid configuration: unexpected argument %q (flags look like --option.path=value)", a)
		}
		name, value, hasValue := strings.Cut(a[2:], "=")
		if !hasValue {
			if i+1 >= len(args) {
				return nil, fmt.Errorf("invalid configuration: flag --%s needs a value", name)
			}
			i++
			value = args[i]
		}
		if _, dup := out[name]; dup {
			return nil, fmt.Errorf("invalid configuration: flag --%s is given twice", name)
		}
		out[name] = value
	}
	return out, nil
}

// Tree returns the effective configuration as nested maps under the
// component, in the shape the schema describes.
func (c *Config) Tree() map[string]any { return c.tree(false) }

// Masked is Tree with every secret that is set replaced by "***" (FR-7.6).
func (c *Config) Masked() map[string]any { return c.tree(true) }

func (c *Config) tree(mask bool) map[string]any {
	root := map[string]any{}
	for path, v := range c.values {
		if mask && c.options[path].Secret && v != "" {
			v = "***"
		}
		parts := strings.Split(path, ".")[1:]
		cur := root
		for _, p := range parts[:len(parts)-1] {
			next, ok := cur[p].(map[string]any)
			if !ok {
				next = map[string]any{}
				cur[p] = next
			}
			cur = next
		}
		cur[parts[len(parts)-1]] = v
	}
	return root
}

// MaskedJSON is the effective configuration with secrets masked, as one
// JSON object with sorted keys, for the startup log.
func (c *Config) MaskedJSON() string {
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(map[string]any{c.component: c.Masked()})
	return strings.TrimSpace(b.String())
}

func (c *Config) get(path string) any {
	full := c.component + "." + path
	if _, ok := c.options[full]; !ok {
		panic("config: no such option " + full)
	}
	return c.values[full]
}

// String returns a string or enum option. path is relative to the component.
func (c *Config) String(path string) string { s, _ := c.get(path).(string); return s }

// Bool returns a boolean option.
func (c *Config) Bool(path string) bool { b, _ := c.get(path).(bool); return b }

// Int returns an integer option.
func (c *Config) Int(path string) int64 { i, _ := c.get(path).(int64); return i }

// Duration returns a duration option.
func (c *Config) Duration(path string) time.Duration {
	d, _ := time.ParseDuration(c.String(path))
	return d
}

// Warnings lists settings that are valid but deserve a line in the
// startup log (FR-8.6).
func (c *Config) Warnings() []string {
	var out []string
	for path, v := range c.values {
		if strings.HasSuffix(path, ".allowUnauthenticatedNonLoopback") && v == true {
			out = append(out, fmt.Sprintf("%s is true: unauthenticated access may be exposed beyond this host", path))
		}
	}
	if c.component == Verdict && c.Bool("interfaces.management.enabled") && !isLoopback(c.String("interfaces.management.listen")) {
		out = append(out, "interfaces.management.listen is not a loopback address: /healthz, /readyz and /metrics have no authentication in Phase 1; restrict access to this port at the network level")
	}
	issuers := []string{"interfaces.http.auth.jwt", "interfaces.grpc.auth.jwt"}
	switch c.component {
	case Studio:
		issuers = []string{"auth.oidc"}
	case Operator:
		issuers = nil
		if u := c.String("studio.url"); strings.HasPrefix(u, "http://") && !loopbackURL(u) {
			out = append(out, "studio.url is a plain HTTP address: the token and the policies travel unencrypted; use https")
		}
		if c.String("studio.token") == "" {
			out = append(out, "studio.token is empty: Studio accepts the operator only if it runs without authentication")
		}
		if c.String("kubernetes.namespace") == "" {
			out = append(out, "kubernetes.namespace is empty: Policy objects of every namespace are brought into Studio, so whoever may create one anywhere in the cluster can ask Studio to publish")
		}
	case Mirror:
		issuers = nil
		if u := c.String("upstream.url"); strings.HasPrefix(u, "http://") && !loopbackURL(u) {
			out = append(out, "upstream.url is a plain HTTP address: the upstream key and the bundles travel unencrypted; use https")
		}
		if c.String("upstream.trustedKeys") == "" {
			out = append(out, "upstream.trustedKeys is empty: the mirror serves what the upstream sends without checking a signature; runtimes that set verdict.sync.trustedKeys still check for themselves")
		}
	}
	for _, p := range issuers {
		for _, k := range []string{"issuer", "jwksUrl"} {
			if u := c.String(p + "." + k); strings.HasPrefix(u, "http://") && !loopbackURL(u) {
				out = append(out, fmt.Sprintf("%s.%s is a plain HTTP address: whoever can answer for it can issue tokens; use https", p, k))
			}
		}
	}
	if c.component == Verdict {
		for _, k := range []string{"sync.url", "sync.push.url"} {
			u := c.String(k)
			if !strings.HasPrefix(u, "http://") || loopbackURL(u) {
				continue
			}
			if c.String("sync.trustedKeys") == "" {
				out = append(out, fmt.Sprintf("%s is a plain HTTP address and sync.trustedKeys is empty: whoever can answer for that address decides the policies; use https, or sign the bundles", k))
			}
			if c.String("sync.apiKey") != "" {
				out = append(out, fmt.Sprintf("%s is a plain HTTP address: sync.apiKey is sent to it unencrypted; use https", k))
			}
		}
	}
	sort.Strings(out)
	return out
}

// openSocket reports a listen address that is a Unix domain socket whose
// mode lets every local user connect.
func (c *Config) openSocket(listenPath string) bool {
	if _, ok := SocketPath(c.String(listenPath)); !ok {
		return false
	}
	mode, err := strconv.ParseUint(c.String("interfaces.socketMode"), 8, 32)
	return err == nil && mode&0o007 != 0
}

func loopbackURL(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil {
		return false
	}
	return u.Hostname() == "localhost" || (net.ParseIP(u.Hostname()) != nil && net.ParseIP(u.Hostname()).IsLoopback())
}

func isLoopback(listen string) bool {
	if _, ok := SocketPath(listen); ok {
		// A Unix domain socket is not reachable from the network; the
		// file mode decides who may connect.
		return true
	}
	host, _, err := net.SplitHostPort(listen)
	if err != nil {
		return false
	}
	if host == "localhost" {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// crossChecks are the rules that span several options (FR-8.4, FR-8.6).
func (c *Config) crossChecks() []string {
	var problems []string
	listeners := map[string]string{} // address -> option
	listen := func(path string) {
		addr := c.String(path)
		if _, unix := SocketPath(addr); unix {
			if other, dup := listeners[addr]; dup {
				problems = append(problems, fmt.Sprintf("%s.%s and %s.%s both listen on %s; each interface needs its own address", c.component, other, c.component, path, addr))
				return
			}
			listeners[addr] = path
			return
		}
		_, port, err := net.SplitHostPort(addr)
		p, perr := strconv.Atoi(port)
		if err != nil || perr != nil || p < 0 || p > 65535 {
			problems = append(problems, fmt.Sprintf("%s.%s: %q is not a host:port address with a port between 0 and 65535, nor unix:/path", c.component, path, addr))
			return
		}
		if other, dup := listeners[addr]; dup && p != 0 {
			problems = append(problems, fmt.Sprintf("%s.%s and %s.%s both listen on %s; each interface needs its own address", c.component, other, c.component, path, addr))
			return
		}
		listeners[addr] = path
	}
	switch c.component {
	case Verdict:
		for _, i := range []string{"http", "grpc", "management"} {
			if c.Bool("interfaces." + i + ".enabled") {
				listen("interfaces." + i + ".listen")
			}
		}
		for _, i := range []string{"http", "grpc"} {
			p := "interfaces." + i
			if !c.Bool(p + ".enabled") {
				continue
			}
			switch c.String(p + ".auth.mode") {
			case "jwt":
				problems = append(problems, c.tokenIssuer("verdict."+p+".auth.jwt", p+".auth.jwt", "jwt")...)
			case "mtls":
				if !c.Bool(p + ".tls.enabled") {
					problems = append(problems, fmt.Sprintf("verdict.%s.auth.mode: mtls needs TLS on this listener; set verdict.%s.tls.enabled with a certificate and key", p, p))
				}
				if c.String(p+".auth.mtls.clientCaFile") == "" {
					problems = append(problems, fmt.Sprintf("verdict.%s.auth.mtls.clientCaFile is required when the authentication mode is mtls: the certificate authorities whose client certificates are accepted", p))
				}
			}
		}
		for _, i := range []string{"http", "grpc"} {
			p := "interfaces." + i
			if c.Bool(p+".enabled") && c.String(p+".auth.mode") == "none" && c.openSocket(p+".listen") && !c.Bool(p+".auth.allowUnauthenticatedNonLoopback") {
				problems = append(problems, fmt.Sprintf("verdict.%s: authentication mode none on a Unix socket that every local user can open (verdict.interfaces.socketMode %s); use a mode that ends in 0, choose an authentication mode, or acknowledge with verdict.%s.auth.allowUnauthenticatedNonLoopback: true", p, c.String("interfaces.socketMode"), p))
			}
		}
		url, file := c.String("sync.url"), c.String("sync.bundleFile")
		if url == "" && file == "" {
			o := c.options[Verdict+".sync.url"]
			problems = append(problems, fmt.Sprintf("verdict.sync.url is required unless verdict.sync.bundleFile names a bundle to start from: set it in the config file, with %s or with %s", o.Env(), o.Flag()))
		}
		if c.Bool("interfaces.http.enabled") && c.Bool("interfaces.http.adapters.guardrail") && c.String("interfaces.http.guardrail.policy") == "" && strings.TrimSpace(c.String("interfaces.http.guardrail.policies")) == "" {
			problems = append(problems, "verdict.interfaces.http.adapters.guardrail needs a policy to answer with: set verdict.interfaces.http.guardrail.policy, or verdict.interfaces.http.guardrail.policies for policies by stage")
		}
		if c.Bool("interfaces.http.enabled") && c.Bool("interfaces.http.adapters.authzen") && c.String("interfaces.http.authzen.policy") == "" && strings.TrimSpace(c.String("interfaces.http.authzen.policies")) == "" {
			problems = append(problems, "verdict.interfaces.http.adapters.authzen needs a policy to answer with: set verdict.interfaces.http.authzen.policy, or verdict.interfaces.http.authzen.policies for policies by resource type")
		}
		if c.Bool("sync.saveBundle") && (url == "" || file == "") {
			problems = append(problems, "verdict.sync.saveBundle needs both verdict.sync.url (where bundles come from) and verdict.sync.bundleFile (where to write them)")
		}
		if c.Bool("sync.push.enabled") {
			switch {
			case url == "":
				problems = append(problems, "verdict.sync.push.enabled needs verdict.sync.url: a notification only says that a new bundle is there, and the bundle is pulled from that URL")
			case c.String("sync.push.url") == "" && PushURL(url) == "":
				problems = append(problems, "verdict.sync.push.url is required: verdict.sync.url does not end in /latest, so the address of the notification stream cannot be derived from it")
			}
			if c.Duration("sync.push.idleTimeout") < time.Second {
				problems = append(problems, "verdict.sync.push.idleTimeout must be at least 1s")
			}
		}
		if c.Bool("decisionLog.ship.enabled") {
			if c.String("decisionLog.ship.url") == "" && DecisionsURL(c.String("sync.url")) == "" {
				problems = append(problems, "verdict.decisionLog.ship.url is required: verdict.sync.url is empty or does not end in /bundles/latest, so the address of the decision store cannot be derived from it")
			}
			if c.Duration("decisionLog.ship.interval") < 100*time.Millisecond {
				problems = append(problems, "verdict.decisionLog.ship.interval must be at least 100ms")
			}
		}
		if !c.Bool("interfaces.grpc.enabled") && !c.Bool("interfaces.http.endpoints.decide") && !c.Bool("interfaces.http.endpoints.batch") {
			problems = append(problems, "verdict.interfaces: no decision interface is enabled; verdict.interfaces.http.endpoints.decide and .batch are false and verdict.interfaces.grpc is off")
		}
	case Operator:
		listen("interfaces.listen")
		if c.String("studio.url") == "" {
			problems = append(problems, "operator.studio.url is required: the operator has nowhere to bring policies to")
		}
		if c.Duration("resync") < time.Second {
			problems = append(problems, "operator.resync must be at least 1s")
		}
		if c.Duration("studio.timeout") < 100*time.Millisecond {
			problems = append(problems, "operator.studio.timeout must be at least 100ms")
		}
	case Mirror:
		listen("interfaces.listen")
		if c.String("upstream.url") == "" {
			problems = append(problems, "mirror.upstream.url is required: the mirror has nothing to serve without an upstream")
		}
		if c.Duration("upstream.interval") < 100*time.Millisecond {
			problems = append(problems, "mirror.upstream.interval must be at least 100ms")
		}
		if c.Duration("interfaces.events.keepAlive") < time.Second {
			problems = append(problems, "mirror.interfaces.events.keepAlive must be at least 1s")
		}
		if k := c.String("interfaces.apiKey"); k != "" && len(k) < 16 {
			problems = append(problems, fmt.Sprintf("mirror.interfaces.apiKey needs at least 16 characters (%s or %s_FILE)", EnvName("mirror.interfaces.apiKey"), EnvName("mirror.interfaces.apiKey")))
		}
		if c.String("interfaces.apiKey") == "" && c.String("interfaces.environmentKeys") == "" &&
			!isLoopback(c.String("interfaces.listen")) && !c.Bool("interfaces.allowUnauthenticatedNonLoopback") {
			problems = append(problems, "mirror.interfaces: bundles are served without a key on a non-loopback address; set mirror.interfaces.apiKey, or acknowledge with mirror.interfaces.allowUnauthenticatedNonLoopback: true")
		}
	case Studio:
		listen("interfaces.listen")
		if c.Bool("review.required") && c.String("auth.mode") != "oidc" {
			problems = append(problems, "studio.review.required needs studio.auth.mode oidc: a review is the approval of a second person, and with a shared token or without authentication Studio cannot tell people apart")
		}
		if c.Bool("decisions.enabled") {
			if !c.Bool("interfaces.bundles.enabled") {
				problems = append(problems, "studio.decisions.enabled needs studio.interfaces.bundles.enabled: runtimes send decision records with the key of the bundle endpoint")
			}
			if c.Duration("decisions.retention") < time.Minute {
				problems = append(problems, "studio.decisions.retention must be at least 1m")
			}
		}
		if c.String("auth.mode") == "oidc" {
			problems = append(problems, c.tokenIssuer("studio.auth.oidc", "auth.oidc", "oidc")...)
		}
		if c.Bool("distribution.push.sse.enabled") {
			if !c.Bool("interfaces.bundles.enabled") {
				problems = append(problems, "studio.distribution.push.sse.enabled needs studio.interfaces.bundles.enabled: the notification stream is part of the bundle endpoint")
			}
			if c.Duration("distribution.push.sse.keepAlive") < time.Second {
				problems = append(problems, "studio.distribution.push.sse.keepAlive must be at least 1s")
			}
		}
		if k := c.String("interfaces.bundles.apiKey"); k != "" && len(k) < 16 {
			problems = append(problems, fmt.Sprintf("studio.interfaces.bundles.apiKey needs at least 16 characters (%s or %s_FILE)", EnvName("studio.interfaces.bundles.apiKey"), EnvName("studio.interfaces.bundles.apiKey")))
		}
		if open := c.String("auth.mode") == "none" || (c.Bool("interfaces.bundles.enabled") && c.String("interfaces.bundles.apiKey") == "" && c.String("interfaces.bundles.environmentKeys") == ""); open &&
			c.openSocket("interfaces.listen") && !c.Bool("auth.allowUnauthenticatedNonLoopback") {
			problems = append(problems, fmt.Sprintf("studio.interfaces: unauthenticated access on a Unix socket that every local user can open (studio.interfaces.socketMode %s); use a mode that ends in 0, set studio.auth.mode and studio.interfaces.bundles.apiKey, or acknowledge with studio.auth.allowUnauthenticatedNonLoopback: true", c.String("interfaces.socketMode")))
		}
		if c.Bool("interfaces.bundles.enabled") && c.String("interfaces.bundles.apiKey") == "" && c.String("interfaces.bundles.environmentKeys") == "" &&
			!isLoopback(c.String("interfaces.listen")) && !c.Bool("auth.allowUnauthenticatedNonLoopback") {
			problems = append(problems, "studio.interfaces.bundles: the bundle endpoint is open (no apiKey) on a non-loopback address; set studio.interfaces.bundles.apiKey, or acknowledge with studio.auth.allowUnauthenticatedNonLoopback: true")
		}
	}
	return problems
}

// tokenIssuer checks the settings that say whose tokens are accepted
// (ADR-019).
func (c *Config) tokenIssuer(name, path, mode string) []string {
	var problems []string
	for _, k := range []string{"issuer", "audience"} {
		if c.String(path+"."+k) == "" {
			problems = append(problems, fmt.Sprintf("%s.%s is required when the authentication mode is %s", name, k, mode))
		}
	}
	return problems
}
