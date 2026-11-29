// Sets the application version everywhere scripts/check-version.mjs compares
// it: VERSION, the npm launcher, and the ui and www packages with their lock
// files. Used by the fork's Windows release workflow before it builds.
import fs from 'node:fs';
import path from 'node:path';
import { fileURLToPath } from 'node:url';

const version = process.argv[2] ?? '';
if (!/^\d+\.\d+\.\d+$/.test(version)) {
  console.error('usage: node scripts/fork-set-version.mjs <x.y.z>');
  process.exit(2);
}
const root = fileURLToPath(new URL('../', import.meta.url));
const json = (file, change) => {
  const full = path.join(root, file);
  const value = JSON.parse(fs.readFileSync(full, 'utf8'));
  change(value);
  fs.writeFileSync(full, JSON.stringify(value, null, 2) + '\n');
};
fs.writeFileSync(path.join(root, 'VERSION'), version + '\n');
json('package.json', pkg => { pkg.version = version; });
for (const directory of ['ui', 'www']) {
  json(`${directory}/package.json`, pkg => { pkg.version = version; });
  json(`${directory}/package-lock.json`, lock => {
    lock.version = version;
    lock.packages[''].version = version;
  });
}
console.log(`Version set to ${version}`);
