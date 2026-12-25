// What both the image page and the comparison need from the image API.

export const platformName = (p) => [p.os, p.architecture, p.variant].filter(Boolean).join('/') || 'unknown platform';

// The command of a build step as it was written in the Dockerfile, as far as the history tells.
export const stepText = (createdBy) => (createdBy || '')
  .replace(/^\/bin\/sh -c #\(nop\)\s*/, '')
  .replace(/^RUN (\|\d+ .*?)?\/bin\/(ba|a)?sh (-\S+ )*-\w*c\s+/, 'RUN ')
  .replace(/^\/bin\/sh -c\s+/, 'RUN ')
  .replace(/\s*# buildkit$/, '')
  .replace(/\s+/g, ' ')
  .trim();

export const realLayers = (p) => p.layers.filter((l) => l.digest);

const splitEnv = (list) => new Map(list.map((e) => {
  const at = e.indexOf('=');
  return at < 0 ? [e, ''] : [e.slice(0, at), e.slice(at + 1)];
}));

export const envMap = (p) => splitEnv(p.env);

const quote = (args) => args.map((a) => (/[\s"']/.test(a) || a === '' ? JSON.stringify(a) : a)).join(' ');

export const settingsOf = (p) => [
  ['Entrypoint', quote(p.entrypoint)],
  ['Command', quote(p.cmd)],
  ['Ports', p.ports.join(', ')],
  ['User', p.user],
  ['Working directory', p.working_dir],
  ['Volumes', p.volumes.join(', ')],
].filter(([, value]) => value);

const LINK_LABELS = ['org.opencontainers.image.source', 'org.label-schema.vcs-url'];
const COMMIT_LABELS = ['org.opencontainers.image.revision', 'org.label-schema.vcs-ref', 'git-commit', 'git.commit', 'commit'];
const first = (labels, names) => names.map((n) => labels[n]).find(Boolean);

// The Git commit an image was built from, with a link when the repository is on a host that has one.
export const commitOf = (p) => {
  const commit = first(p.labels, COMMIT_LABELS);
  if (!commit) return null;
  const source = (first(p.labels, LINK_LABELS) || '').replace(/\.git$/, '').replace(/\/$/, '');
  const known = /^https:\/\/(github\.com|gitlab\.com|codeberg\.org)\/[\w./-]+$/.test(source) && /^[0-9a-f]{7,64}$/.test(commit);
  return { commit, url: known ? `${source}/${source.includes('gitlab.com') ? '-/' : ''}commit/${commit}` : null };
};

// Changes from one map to another: [key, before, after], where undefined means it is not there.
export const changes = (from, to) => [...new Set([...from.keys(), ...to.keys()])]
  .filter((k) => from.get(k) !== to.get(k))
  .sort()
  .map((k) => [k, from.get(k), to.get(k)]);
