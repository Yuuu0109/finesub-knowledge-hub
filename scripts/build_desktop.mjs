// MyGo adds the contents of resources/windows-amd64 to the root of the
// signed archive. Keep the separate portable download a single executable.
import { execFileSync, execSync } from 'node:child_process';
import { copyFile, mkdir } from 'node:fs/promises';
import { join, resolve } from 'node:path';

const cwd = resolve(import.meta.dirname, '../desktop');
const env = { ...process.env };
delete env.MYGO_UPDATER_PRIVATE_KEY;
delete env.GH_TOKEN;
const options = { cwd, env, stdio: 'inherit' };
execSync('pnpm --dir ../frontend build', options);
execFileSync(process.execPath, ['../scripts/embed_frontend.mjs'], options);

const resources = join(cwd, 'resources/windows-amd64');
await mkdir(resources, { recursive: true });
const launcher = join(resources, 'FineSub Review.exe');
execFileSync('go', ['build', '-trimpath', '-ldflags=-s -w -H=windowsgui', '-o', launcher, './cmd/legacy'], {
  ...options, env: { ...env, GOOS: 'windows', GOARCH: 'amd64', CGO_ENABLED: '0' },
});
for (const name of ['FineSub.Review.exe', 'FineSub.Knowledge.Hub.exe']) {
  await copyFile(launcher, join(resources, name));
}
