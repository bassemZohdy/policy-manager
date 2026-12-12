# GitOps: policies from a Git repository

Keep the policy files in a repository, review changes as pull requests, and let the pipeline bring what was merged into Studio (FR-6.7, [ADR-038](adr/038-gitops-sync.md)).

One command does it:

```bash
pm sync policies/
```

It needs the address of Studio in `POLICY_STUDIO_URL` (or `--studio`) and a token in `POLICY_STUDIO_TOKEN`.

## What it does

1. **Reads every policy file under the directory**, in subdirectories too: each `.yaml`, `.yml` or `.json` file that is not a test-cases file (`NAME.tests.yaml`). A file that is not a policy document stops the run, and so does an id that two files define. Names that start with a dot are passed over.
2. **Validates and tests all of them** with the same Core that Studio and Verdict run. The test cases of `fee.yaml` are in `fee.tests.yaml` beside it. If one file is invalid or one case fails, nothing is sent for any file.
3. **Compares each with Studio** and prints what differs, as the same structural diff as `pm diff`.
4. **Publishes what differs**, a policy after the ones it refers to: the draft is saved, the test cases are saved, and Studio is asked to publish with the commit as the note.
5. **Changes nothing for what is the same.** Run it again and it prints `nothing to do` and writes nothing, not even to the audit log.

`--dry-run` stops after step 3. `--json` prints the result as one JSON document.

```
$ pm sync --dry-run policies/

policies/fees/transfer-fee.yaml: transfer-fee differs from Studio (version 3)
  ~ /body/rules/large/when: "input.amount > 10000" -> "input.amount > 5000"
policies/window.yaml: maintenance-window is unchanged at version 1
legacy-limits is in Studio and not in policies/: left alone

2 policies, 1 to bring into Studio; nothing was changed (--dry-run)
```

## The same gates as a person

The command uses Studio's API with the token it is given. It can do what that identity may do, and no more:

- Studio validates the draft again and runs the saved test cases again.
- Namespace constraints, the rules for agents and every other check of a publish apply.
- **Where Studio requires a review, the sync ends in a request, not in a live policy.** The reviewer sees who asked (the pipeline's identity) and the note (the commit). The pipeline cannot approve its own request. Running the sync again while the request waits does nothing; a newer commit replaces the request.

If a pull request review in Git is your second pair of eyes and you do not want another in Studio, do not require review in Studio for those namespaces. That is a decision about your process, and Studio does not take it for you.

Exit codes: 0 when the command did its work, also when that ended in a review request or in nothing to do. 1 when a policy is invalid, a test case fails, or Studio refuses a policy. 2 when the command could not run.

## The note

`--note TEXT` is written to the audit entry of each publish (`details.comment`) and shown to the reviewer. Without it, and when the directory is in a Git checkout with `git` installed, the note is `commit <hash> <subject>`. If the directory has changes that are not committed, the note says so, because what is published is the files.

## A pipeline

```yaml
# .github/workflows/policies.yml
on:
  pull_request: { paths: ["policies/**"] }
  push: { branches: [main], paths: ["policies/**"] }
jobs:
  policies:
    runs-on: ubuntu-latest
    env:
      POLICY_STUDIO_URL: ${{ vars.POLICY_STUDIO_URL }}
      POLICY_STUDIO_TOKEN: ${{ secrets.POLICY_STUDIO_TOKEN }}
    steps:
      - uses: actions/checkout@v4
      # build or download pm here
      - name: What this pull request would change
        if: github.event_name == 'pull_request'
        run: pm sync --dry-run policies/
      - name: Bring main into Studio
        if: github.event_name == 'push'
        run: pm sync policies/
```

The dry run needs a token that may read; the real run needs one that may write and publish (the roles `author` and `publisher`). Give pull requests from forks neither.

To check files without any Studio, use `pm validate` and `pm test`.

## What it does not do

- **It retires nothing.** A policy that is in Studio and not in the directory is reported and left alone. Studio has no operation to retire a policy, and one directory must not decide about policies it does not hold.
- **It publishes to the first environment only**, like every publish. Promotion to the next environment is a separate step (`pm promote`, or the UI), with its own review where required.
- **It does not watch the repository.** It runs when the pipeline runs it. For a controller that keeps a cluster's objects in step with Studio, see the Kubernetes operator.
- **It is not a transaction.** Policies are published one after another. If Studio refuses the third, the first two are published; the run reports it and exits 1, and the next run picks up where this one stopped.
- **It does not merge.** A draft that somebody saved in Studio's editor for a policy of the directory is replaced, and the run says so. Keep one source of truth per policy: the repository, or the editor.
- **Shared outcome types and profiles** are not synchronised. A policy that names a shared outcome type must carry the definition, as for `pm validate`.
