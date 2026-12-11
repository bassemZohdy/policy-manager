# Studio UI

The web UI of Policy Manager Studio: a form-based policy editor with live
validation, a test panel, and version history. It talks only to the Studio API
(`spec/studio-api.openapi.yaml`) and is served by the Studio binary itself.

- Preact + TypeScript, bundled with esbuild. No inline scripts or styles, so it
  runs under the `default-src 'self'` content security policy Studio sends.
- The build output is committed in `studio-api/ui/dist` and embedded into the
  Studio binary, so `go build` needs no Node toolchain.

## Commands

Run these in this folder (Node 20 or newer):

| Command | What it does |
| --- | --- |
| `npm ci` | Install the pinned dependencies |
| `npm run build` | Build into `../studio-api/ui/dist` |
| `npm run check` | Type-check, build, and verify the committed `dist` matches the sources |
| `npm run e2e` | Start a real Studio binary and drive the UI in Chromium: create, test and publish a policy; then sign in through an identity provider and check what each role sees; then roll a change out to a share of the runtimes, raise the share and roll it back |

`npm run e2e` needs Go (to build Studio) and Playwright with Chromium. Playwright
is not a dependency of this package; install it once (`npm i --no-save
playwright@1.49.1 && npx playwright install chromium`) or point `NODE_PATH` at a
global install.

After changing anything under `src/`, run `npm run build` and commit the changed
`dist` files with the sources. CI fails when they differ.

## Layout

| Path | Contents |
| --- | --- |
| `src/api.ts` | Studio API client and types |
| `src/auth.ts` | Sign-in with an identity provider (authorization code flow with PKCE) |
| `src/app.tsx` | Shell, routing, policy list, editor tabs, and the Reviews, Decisions and Runtimes pages |
| `src/form.tsx` | The policy form (about, input, outcome, rules, defaults) |
| `src/builder.tsx` | The condition builder of a rule and the decision table editor |
| `src/conditions.ts` | Reads and writes the conditions the builder can show; tested by `test/conditions.test.mjs` (`npm test`) |
| `src/fields.tsx` | Shared form controls |
| `src/styles.css` | All styles |
| `e2e/ui.e2e.mjs` | Browser test against a real Studio |
| `e2e/signin.e2e.mjs` | Browser test of sign-in and roles, with an identity provider that runs inside the script |
| `e2e/rollout.e2e.mjs` | Browser test of gradual rollout and rollback on the Runtimes page |
| `e2e/model.e2e.mjs` | Browser test of a shared outcome type, a reference to another policy and escalate |
