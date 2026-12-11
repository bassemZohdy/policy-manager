// Builds the UI into ../studio-api/ui/dist, where the Studio binary embeds
// it. The output is committed, so `go build` needs no Node. With --verify
// it checks instead that the committed output matches the sources.
import { build } from 'esbuild';
import { cp, mkdir, readFile, readdir, rm } from 'node:fs/promises';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { fileURLToPath } from 'node:url';

const root = fileURLToPath(new URL('.', import.meta.url));
const committed = join(root, '..', 'studio-api', 'ui', 'dist');
const verify = process.argv.includes('--verify');
const out = verify ? join(tmpdir(), `studio-ui-verify-${process.pid}`) : committed;

await rm(out, { recursive: true, force: true });
await mkdir(out, { recursive: true });
await build({
  entryPoints: [join(root, 'src', 'app.tsx')],
  bundle: true,
  minify: true,
  format: 'esm',
  target: 'es2022',
  outfile: join(out, 'app.js'),
  legalComments: 'none',
  logLevel: 'warning',
});
await cp(join(root, 'src', 'index.html'), join(out, 'index.html'));
await cp(join(root, 'src', 'styles.css'), join(out, 'styles.css'));

if (verify) {
  const names = (await readdir(out)).sort();
  const have = (await readdir(committed)).sort();
  let stale = names.join() !== have.join();
  for (const n of names) {
    if (stale) break;
    stale = !(await readFile(join(out, n))).equals(await readFile(join(committed, n)));
  }
  await rm(out, { recursive: true, force: true });
  if (stale) {
    console.error('studio-api/ui/dist is out of date: run `npm run build` in studio-ui and commit the result');
    process.exit(1);
  }
  console.log('studio-api/ui/dist matches the sources');
}
