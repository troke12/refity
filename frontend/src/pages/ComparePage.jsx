import { useEffect, useState } from 'react';
import { Link, useParams, useSearchParams } from 'react-router-dom';
import { ArrowLeftRight } from 'lucide-react';
import { groupsAPI, repositoriesAPI } from '../services/api';
import { formatBytes } from '../utils/formatBytes';
import { formatDate, timeAgo } from '../utils/formatDate';
import { errorMessage, plural } from '../utils/image';
import { changes, commitOf, envMap, platformName, realLayers, settingsOf, stepText } from '../utils/inspect';
import { IconButton, Notice, SkeletonRows } from '../components/ui';
import { fullNameOf, repositoryLink, titleOf } from '../components/RepositoryTable';
import Shell from '../components/Shell';

function LayerList({ title, sign, layers }) {
  if (layers.length === 0) return null;
  return (
    <section className="block">
      <h2>{title}</h2>
      <ol className="layers">
        {layers.map((l, i) => (
          <li key={`${i}-${l.digest}`} className={sign === '+' ? 'is-added' : 'is-removed'}>
            <code title={stepText(l.created_by)}>{stepText(l.created_by) || l.digest.slice(7, 19)}</code>
            <span className="layer-size">{sign}{formatBytes(l.size)}</span>
          </li>
        ))}
      </ol>
    </section>
  );
}

function Changes({ title, list }) {
  if (list.length === 0) return null;
  const cell = (v) => (v === undefined ? <span className="muted">not set</span> : v || <span className="muted">empty</span>);
  return (
    <section className="block">
      <h2>{title}</h2>
      <dl className="pairs changes">
        {list.map(([k, before, after]) => (
          <div key={k}>
            <dt>{k}</dt>
            <dd>{before === undefined ? cell(before) : <del>{cell(before)}</del>}{after === undefined ? cell(after) : <ins>{cell(after)}</ins>}</dd>
          </div>
        ))}
      </dl>
    </section>
  );
}

function Comparison({ from, to, names }) {
  const a = from.platforms;
  // Same platform on both sides; without a match the first of each.
  const pairs = to.platforms.map((p) => [a.find((q) => platformName(q) === platformName(p)), p]).filter(([p]) => p);
  const usable = pairs.length > 0 ? pairs : [[a[0], to.platforms[0]]].filter(([p, q]) => p && q);
  const [index, setIndex] = useState(0);
  const pair = usable[index] || usable[0];
  if (!pair) return <Notice kind="warning">These images have no platforms that can be compared.</Notice>;
  const [p, q] = pair;

  const before = realLayers(p);
  const after = realLayers(q);
  const had = new Set(before.map((l) => l.digest));
  const has = new Set(after.map((l) => l.digest));
  const added = after.filter((l) => !had.has(l.digest));
  const removed = before.filter((l) => !has.has(l.digest));
  const shared = after.length - added.length;
  const sum = (list) => list.reduce((n, l) => n + l.size, 0);
  const difference = q.size - p.size;
  const commits = [commitOf(p)?.commit, commitOf(q)?.commit];
  const settings = [...(p.error || q.error ? [] : changes(new Map(settingsOf(p)), new Map(settingsOf(q))))];
  const env = p.error || q.error ? [] : changes(envMap(p), envMap(q));
  const labels = p.error || q.error ? [] : changes(new Map(Object.entries(p.labels)), new Map(Object.entries(q.labels)));

  return (
    <>
      {usable.length > 1 && (
        <div className="segments" role="group" aria-label="Platform">
          {usable.map(([, r], i) => <button key={r.digest} type="button" aria-pressed={i === index} onClick={() => setIndex(i)}>{platformName(r)}</button>)}
        </div>
      )}
      <div className="result-head">
        <h2>
          {from.digest === to.digest && 'Both tags point at the same image'}
          {from.digest !== to.digest && difference === 0 && 'Same size'}
          {difference !== 0 && `${formatBytes(Math.abs(difference))} ${difference > 0 ? 'larger' : 'smaller'}`}
        </h2>
        <p>
          {formatBytes(p.size)} in {names[0]}, {formatBytes(q.size)} in {names[1]}.
          {added.length + removed.length > 0 && ` A server that has ${names[0]} downloads ${formatBytes(sum(added))} for ${names[1]}; ${plural(shared, 'layer')} stay the same.`}
          {commits[0] && commits[1] && commits[0] !== commits[1] && <> Commit <code>{commits[0].slice(0, 9)}</code> to <code>{commits[1].slice(0, 9)}</code>.</>}
        </p>
      </div>
      {(p.error || q.error) && <Notice kind="warning">The settings of one image could not be read, so only the layers are compared.</Notice>}
      <LayerList title={`Only in ${names[1]}`} sign="+" layers={added} />
      <LayerList title={`Only in ${names[0]}`} sign="−" layers={removed} />
      <Changes title="How it starts" list={settings} />
      <Changes title="Environment" list={env} />
      <Changes title="Labels" list={labels} />
    </>
  );
}

function ComparePage() {
  const { groupName: group, repoName: name } = useParams();
  const fullName = fullNameOf(group, name);
  const [params, setParams] = useSearchParams();
  const from = params.get('from') || '';
  const to = params.get('to') || '';
  const [tags, setTags] = useState([]);
  const [images, setImages] = useState(null);
  const [error, setError] = useState('');

  useEffect(() => {
    groupsAPI.getTags(group, name).then((r) => setTags(r.tags || []), () => setTags([]));
  }, [group, name]);

  useEffect(() => {
    let current = true;
    setImages(null);
    setError('');
    if (!from || !to) return undefined;
    Promise.all([from, to].map((t) => repositoriesAPI.image(fullName, t)))
      .then((list) => current && setImages(list))
      .catch((e) => current && setError(e.response?.status === 404 ? 'One of these tags does not exist any more.' : errorMessage(e)));
    return () => { current = false; };
  }, [fullName, from, to]);

  const choose = (next) => setParams({ from, to, ...next }, { replace: true });
  const options = (value) => (
    <>
      {!tags.some((t) => t.name === value) && <option value={value}>{value}</option>}
      {tags.map((t) => <option key={t.name} value={t.name}>{t.name}</option>)}
    </>
  );
  const pushed = (value) => {
    const tag = tags.find((t) => t.name === value);
    return tag && <small title={formatDate(tag.created_at)}>Pushed {timeAgo(tag.created_at)}</small>;
  };

  return (
    <Shell
      title={`Compare ${titleOf(name)}`}
      heading="Compare"
      crumbs={[
        { to: '/', label: 'Registry' },
        { to: `/group/${encodeURIComponent(group)}`, label: group },
        { to: repositoryLink(group, name), label: titleOf(name) },
      ]}
    >
      <div className="compare-choice">
        <label className="field"><span>Before</span><select className="input" value={from} onChange={(e) => choose({ from: e.target.value })}>{options(from)}</select>{pushed(from)}</label>
        <IconButton label="Swap" icon={ArrowLeftRight} onClick={() => choose({ from: to, to: from })} />
        <label className="field"><span>After</span><select className="input" value={to} onChange={(e) => choose({ to: e.target.value })}>{options(to)}</select>{pushed(to)}</label>
      </div>
      {error && <Notice>{error} <Link to={repositoryLink(group, name)}>Back to the tags</Link></Notice>}
      {!images && !error && <SkeletonRows />}
      {images && <div className="comparison"><Comparison key={`${images[0].digest}${images[1].digest}`} from={images[0]} to={images[1]} names={[from, to]} /></div>}
    </Shell>
  );
}

export default ComparePage;
