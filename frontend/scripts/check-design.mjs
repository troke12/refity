// Keeps the design in one piece: DESIGN.md must list the same colours as src/tokens.css, and the website on
// the gh-pages branch should use the same tokens.css. Run with `npm run check:design`.
import { execFileSync } from 'node:child_process';
import { readFileSync } from 'node:fs';

const root = new URL('../../', import.meta.url);
const read = (path) => readFileSync(new URL(path, root), 'utf8').replace(/\r\n/g, '\n');
const css = read('frontend/src/tokens.css');

const [light, dark = ''] = css.split(":root[data-theme='dark']");
const colours = new Map();
for (const [prefix, block] of [['', light], ['dark-', dark]]) {
  for (const [, name, value] of block.matchAll(/--([\w-]+):\s*(#[0-9a-fA-F]{3,8});/g)) colours.set(prefix + name, value.toLowerCase());
}
const frontmatter = read('DESIGN.md').split(/^---$/m)[1] ?? '';
const section = frontmatter.match(/^colors:\n((?: {2}.*\n)+)/m)?.[1] ?? '';
const documented = new Map([...section.matchAll(/^ {2}([\w-]+): "(#[0-9a-fA-F]{3,8})"$/gm)].map(([, name, value]) => [name, value.toLowerCase()]));

const problems = [];
for (const [name, value] of colours) {
  if (documented.get(name) !== value) problems.push(`${name} is ${value} in tokens.css, but ${documented.get(name) ?? 'missing'} in DESIGN.md`);
}
for (const name of documented.keys()) if (!colours.has(name)) problems.push(`${name} is in DESIGN.md, but not in tokens.css`);
if (colours.size === 0) problems.push('no colours found in tokens.css');

let site = null;
try {
  site = execFileSync('git', ['show', 'origin/gh-pages:tokens.css'], { cwd: root, encoding: 'utf8', stdio: ['ignore', 'pipe', 'ignore'] }).replace(/\r\n/g, '\n');
} catch {
  console.log('The website was not checked: origin/gh-pages is not available here, or has no tokens.css.');
}
if (site !== null && site !== css) {
  // Not an error: the website is updated with the release, after the change itself.
  console.log(`${process.env.GITHUB_ACTIONS ? '::warning::' : 'Warning: '}tokens.css of the website (gh-pages) differs from frontend/src/tokens.css. Copy it over.`);
}
if (problems.length > 0) {
  console.error(`The design is out of sync:\n${problems.map((p) => `- ${p}`).join('\n')}`);
  process.exit(1);
}
console.log(`DESIGN.md matches tokens.css (${colours.size} colours).`);
