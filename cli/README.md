# pm, the command line

`pm` validates, tests, compares and publishes policy files (FR-6.1). It uses
the same Core as Studio and Verdict, so a file that passes here passes there.
It is made for CI: every command reports through its exit code.

```
go build -o pm ./cli/cmd/pm
```

## Commands

| Command | What it does | Needs Studio |
|---|---|---|
| `pm validate [--json] FILE...` | Checks each file against the schema and the semantic rules, and compiles every expression. Reports every file, then fails if any is invalid. A reference to another policy is looked up among the policy files in the same directory; a shared outcome type needs its definition written next to the name, because the registry is in Studio. | no |
| `pm test [--json] [--tests FILE] POLICY` | Validates the policy, then runs its test cases. | no |
| `pm diff [--json] OLD NEW` | Lists the differences between two policy documents. | only for `studio:` references |
| `pm publish [--tests FILE] [--note TEXT] [--studio URL] POLICY` | Validates and tests locally, then saves the draft and the test cases in Studio and publishes. | yes |
| `pm sync [--dry-run] [--note TEXT] [--json] [--studio URL] DIRECTORY` | Brings every policy file under DIRECTORY into Studio: validates and tests them all, shows what differs, publishes what differs. See [docs/gitops.md](../docs/gitops.md). | yes |
| `pm promote --policy ID --version N --to ENVIRONMENT [--studio URL]` | Makes a published version active in an environment (ADR-020). `publish` already makes a new version active in the first environment. | yes |
| `pm keygen --out FILE` | Makes an Ed25519 key pair for signing bundles (ADR-018). The private key is written to FILE, readable only by its owner; the public key is printed. | no |
| `pm version` | Prints the version of the command line. | no |

Flags come before file names. A policy file is YAML or JSON.

## Exit codes

| Code | Meaning |
|---|---|
| 0 | The command did its work and found nothing wrong. For `diff`: no differences. |
| 1 | The policy is invalid, a test case failed, Studio refused the publish for either reason or because of the state of the policy, Studio refused a promotion because the version was never active in the environment before, or (for `diff`) the documents differ. |
| 2 | The command could not do its work: wrong usage, a file that cannot be read, a test file that is not well formed, the network, or any other answer from Studio. |

## Test cases

The test cases of `policy.yaml` are read from `policy.tests.yaml` beside it
(`.tests.yml` and `.tests.json` also work), or from the file `--tests` names.
The format is `spec/test-cases.schema.json`:

```yaml
tests:
- name: night is frozen
  input: { hourUtc: 23 }
  expect: { status: FIRED, outcome: HOLD }
- name: day is open
  input: { hourUtc: 12 }
  expect: { status: NOT_APPLICABLE }
```

`expect` names the parts of the output that must match; a part that is left
out is not checked. The parts are `status`, `outcome`, `reason`,
`obligations`, `defaultApplied`, `onIndeterminateApplied`, and `rule` (a rule
or table row that must have fired). Numbers compare by value.

A policy without test cases passes `pm test`: there is nothing to fail.

## Diff

`OLD` and `NEW` are files, or references into Studio: `studio:ID@3` is
published version 3 of the policy, `studio:ID@draft` is its draft.

```
pm diff policies/fee.yaml studio:transfer-fee@draft
~ /body/rules/large/when: "input.amount > 10000" -> "input.amount > 5000"
+ /body/rules/vip: {"id":"vip","then":{"outcome":0},"when":"input.tier == \"vip\""}
```

The comparison is structural: the order of the keys of an object does not
count, YAML and JSON are the same, and the `version` field is ignored. Rules,
table rows and columns are matched by id, so a rule keeps its path when
another is inserted before it; a rule whose position changed is `moved`.

## Publish

`pm publish` needs the address of Studio, from `--studio` or the environment
variable `POLICY_STUDIO_URL`, and reads the token from `POLICY_STUDIO_TOKEN`.
The token has no flag, so it does not show in process lists.

1. The file is validated and its test cases run locally. On a failure
   nothing is sent.
2. The draft is created or replaced in Studio, and the test cases are saved
   beside the policy.
3. Studio publishes: it validates again and runs the saved test cases again,
   and refuses the publish if either fails.

Publishing a file that is already the latest version changes nothing and
exits 0, so the command is safe to run on every build of the main branch.

Where Studio requires a review (FR-2.15), publishing stores a request and
the command says so: the policy is not live until a reviewer approves, and
the exit code is 0 because the command did its work. `--note` is the comment
the reviewer sees; it is also written to the audit entry of the publish.

A draft that someone else is editing in Studio is replaced by the file. Keep
one source of truth per policy: the repository or the Studio editor.

## In CI

```yaml
- run: go build -o pm ./cli/cmd/pm
- run: ./pm validate policies/*.yaml
- run: for f in policies/*.yaml; do case "$f" in *.tests.yaml) ;; *) ./pm test "$f" || exit 1 ;; esac; done
- run: ./pm sync policies/          # every policy of the directory; see docs/gitops.md
  if: github.ref == 'refs/heads/main'
  env:
    POLICY_STUDIO_URL: ${{ vars.POLICY_STUDIO_URL }}
    POLICY_STUDIO_TOKEN: ${{ secrets.POLICY_STUDIO_TOKEN }}
```
