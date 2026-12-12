package config

import (
	"fmt"
	"strings"
)

// Reference renders docs/configuration.md from the schema (FR-7.3). It is
// generated, never edited: `go run ./config/cmd/configdoc` rewrites the file
// and a test fails when the committed copy is stale.
func Reference() (string, error) {
	opts, err := Options()
	if err != nil {
		return "", err
	}
	var b strings.Builder
	b.WriteString(`# Configuration reference

<!-- Generated from config/config.schema.json by ` + "`go run ./config/cmd/configdoc`" + `. Do not edit. -->

Every operational setting of Verdict, Studio, the bundle mirror and the Kubernetes operator (ADR-007, FR-7.1 to FR-7.6). Nothing on this page can change a
decision: settings that can (defaults, failure modes, combinators, outcome types, the condition language) live in
the policy and travel in the bundle.

## Precedence

From lowest to highest. A higher source replaces a lower one, option by option.

1. Built-in defaults, listed below.
2. A config file in YAML or JSON, named by ` + "`--config <path>`" + ` or ` + "`PM_CONFIG_FILE`" + `. Its top-level keys are ` + "`verdict`" + `,
   ` + "`studio`" + `, ` + "`mirror`" + ` and ` + "`operator`" + `; each component reads its own section.
3. Environment variables.
4. Command-line flags, ` + "`--<option path>=<value>`" + `, for example ` + "`--verdict.sync.interval=30s`" + `.

## Environment variable names

The name is derived from the option path: the prefix ` + "`PM_`" + `, dots become underscores, camelCase words are split,
everything is upper case. ` + "`verdict.sync.interval`" + ` is ` + "`PM_VERDICT_SYNC_INTERVAL`" + ` and
` + "`verdict.interfaces.http.maxRequestBytes`" + ` is ` + "`PM_VERDICT_INTERFACES_HTTP_MAX_REQUEST_BYTES`" + `.

A secret can also be read from a file: append ` + "`_FILE`" + ` to its variable and set it to a path, for example
` + "`PM_VERDICT_INTERFACES_HTTP_AUTH_API_KEY_FILE=/run/secrets/verdict-api-key`" + `. Setting both forms is an error.

## Validation

The effective configuration is validated at startup against ` + "`config/config.schema.json`" + `. An unknown option, file key,
` + "`PM_*`" + ` variable or flag, a value of the wrong type, a missing required option, or an option of a
later phase that is switched on stops the process with a message that names the option. Nothing is ignored
silently: the whole config file is checked, including the sections of the other components, and the prefix
` + "`PM_`" + ` is reserved, so a variable with that prefix that names no option of any component is an error. Two
interfaces cannot share a listen address. The effective configuration is logged at startup with secrets masked.

Durations are a number and a unit: ` + "`ms`, `s`, `m` or `h`" + `. Listen addresses are ` + "`host:port`" + `.
`)
	for _, comp := range []struct{ name, title string }{{Verdict, "Verdict"}, {Studio, "Studio"}, {Mirror, "Mirror"}, {Operator, "Operator"}} {
		fmt.Fprintf(&b, "\n## %s\n\n", comp.title)
		b.WriteString("| Option | Environment variable | Type | Default | Secret | Description |\n|---|---|---|---|---|---|\n")
		for _, o := range opts {
			if o.Component != comp.name {
				continue
			}
			typ := o.Type
			if o.Type == "enum" {
				typ = "`" + strings.Join(o.Enum, "`, `") + "`"
			}
			def := "required"
			if o.HasDefault {
				def = fmt.Sprintf("`%v`", o.Default)
				if o.Default == "" {
					def = "empty"
				}
			}
			secret := "no"
			if o.Secret {
				secret = "yes"
			}
			desc := strings.ReplaceAll(o.Description, "|", "\\|")
			if o.Phase > 0 {
				desc += fmt.Sprintf(" Phase %d: the option is reserved and must keep its default.", o.Phase)
			}
			fmt.Fprintf(&b, "| `%s` | `%s` | %s | %s | %s | %s |\n", o.Path, o.Env(), typ, def, secret, desc)
		}
	}
	b.WriteString(`
## Purpose profiles

Profiles are authoring configuration: data, not code (FR-7.7). The built-in profiles are the files in
` + "`config/profiles/`" + `, validated against ` + "`config/profile.schema.json`" + `. ` + "`studio.profiles.dir`" + ` names a directory with
more ` + "`*.yaml`" + ` files; adding a file there adds a profile with no code change. A profile pre-fills a new policy, and
the policy then carries the values itself. Nothing is inherited from a profile at runtime.
`)
	return b.String(), nil
}
