import { useCallback, useEffect, useRef, useState } from 'react';
import { Link, useSearchParams } from 'react-router-dom';
import { ArrowLeftRight, CircleAlert, CircleCheck, Copy, DatabaseBackup, KeyRound, Recycle, RotateCcw, Settings2, ShieldAlert, Trash2, Upload, FolderPlus } from 'lucide-react';
import { activityAPI } from '../services/api';
import { formatDate } from '../utils/formatDate';
import { errorMessage } from '../utils/image';
import { Button, Notice, SearchField, SkeletonRows } from '../components/ui';
import { repositoryLink } from '../components/RepositoryTable';
import Shell from '../components/Shell';

const FILTERS = {
  '': ['Everything'],
  push: ['Pushes', 'push'],
  move: ['Moved tags', 'tag.move'],
  delete: ['Deleted and restored', 'tag.delete,image.delete,repository.delete,group.delete,trash.restore,trash.purge'],
  access: ['Users and tokens', 'user.create,user.change,user.delete,token.create,token.revoke'],
  settings: ['Settings, cleanup and backups', 'settings.change,cleanup.run,backup.run,copy.run'],
  problem: ['Problems', 'problem,recovered'],
  vulnerability: ['Vulnerabilities', 'vulnerability.found'],
};

const short = (target) => (target.startsWith('sha256:') ? target.slice(7, 19) : target);

// Icon and words for each action. {it} is the image, repository or name it is about.
const ACTIONS = {
  push: [Upload, 'pushed'],
  'tag.move': [ArrowLeftRight, 'moved'],
  'tag.delete': [Trash2, 'removed the tag'],
  'image.delete': [Trash2, 'deleted the image'],
  'repository.delete': [Trash2, 'deleted the repository'],
  'repository.create': [FolderPlus, 'created the repository'],
  'group.create': [FolderPlus, 'created the group'],
  'group.delete': [Trash2, 'deleted the group'],
  'trash.restore': [RotateCcw, 'restored'],
  'trash.purge': [Trash2, 'deleted for good'],
  'user.create': [KeyRound, 'created the user'],
  'user.change': [KeyRound, 'changed the user'],
  'user.delete': [KeyRound, 'deleted the user'],
  'token.create': [KeyRound, 'created the token'],
  'token.revoke': [KeyRound, 'revoked the token'],
  'settings.change': [Settings2, 'changed the settings:'],
  'cleanup.run': [Recycle, 'ran a cleanup'],
  'copy.run': [Copy, 'updated the second copy:'],
  'backup.run': [DatabaseBackup, 'backed up the database'],
  'vulnerability.found': [ShieldAlert, 'found something in'],
  problem: [CircleAlert, 'reported a problem'],
  recovered: [CircleCheck, 'reported'],
};

const dayFormat = new Intl.DateTimeFormat('en-GB', { weekday: 'long', day: 'numeric', month: 'long', year: 'numeric' });
const timeFormat = new Intl.DateTimeFormat('en-GB', { hour: '2-digit', minute: '2-digit' });

function Subject({ entry }) {
  const { repository, target } = entry;
  if (!repository) return target ? <strong>{short(target)}</strong> : null;
  const text = `${repository}${target ? `${target.startsWith('sha256:') ? '@' : ':'}${short(target)}` : ''}`;
  const [group, name] = repository.split('/');
  return name ? <Link to={repositoryLink(group, name)}>{text}</Link> : <strong>{text}</strong>;
}

function Entry({ entry }) {
  const [Icon, verb] = ACTIONS[entry.action] || [Settings2, entry.action];
  const isProblem = entry.action === 'problem' || entry.action === 'vulnerability.found';
  return (
    <li className={isProblem ? 'is-problem' : undefined}>
      <Icon aria-hidden="true" />
      <div>
        <p>
          <strong>{entry.actor_kind === 'system' ? 'Refity' : entry.actor}</strong>
          {entry.actor_kind === 'token' && <span className="shared">Token</span>} {verb} <Subject entry={entry} />
        </p>
        {entry.detail && <small>{entry.detail}</small>}
      </div>
      <time dateTime={entry.at} title={`${formatDate(entry.at)}${entry.ip ? ` from ${entry.ip}` : ''}`}>{timeFormat.format(new Date(entry.at))}</time>
    </li>
  );
}

function Activity() {
  const [params, setParams] = useSearchParams();
  const search = params.get('q') || '';
  const filter = FILTERS[params.get('show')] ? params.get('show') : '';
  const [entries, setEntries] = useState(null);
  const [more, setMore] = useState(false);
  const [isLoading, setIsLoading] = useState(false);
  const [error, setError] = useState('');
  const latest = useRef(0); // answers of an earlier search are dropped

  const load = useCallback(async (before) => {
    latest.current += 1;
    const request = latest.current;
    setIsLoading(true);
    setError('');
    try {
      const result = await activityAPI.list({ q: search || undefined, action: FILTERS[filter][1], before });
      if (request !== latest.current) return;
      setEntries((old) => (before ? [...old, ...result.activity] : result.activity));
      setMore(result.more);
    } catch (e) {
      if (request === latest.current) setError(errorMessage(e));
    } finally {
      if (request === latest.current) setIsLoading(false);
    }
  }, [search, filter]);

  useEffect(() => {
    const timer = setTimeout(load, search ? 250 : 0);
    return () => clearTimeout(timer);
  }, [load, search]);

  const change = (key, value) => setParams((old) => {
    const next = new URLSearchParams(old);
    if (value) next.set(key, value); else next.delete(key);
    return next;
  }, { replace: true });

  const days = [];
  (entries || []).forEach((e) => {
    const day = dayFormat.format(new Date(e.at));
    if (days.at(-1)?.day !== day) days.push({ day, list: [] });
    days.at(-1).list.push(e);
  });

  return (
    <Shell title="History" summary="Who changed what. Kept for 180 days.">
      <div className="toolbar">
        <SearchField label="Find a person, token or image" value={search} onChange={(v) => change('q', v)} />
        <select className="input filter" aria-label="Show" value={filter} onChange={(e) => change('show', e.target.value)}>
          {Object.entries(FILTERS).map(([key, [label]]) => <option key={key} value={key}>{label}</option>)}
        </select>
      </div>
      {error && <Notice action={<Button size="small" onClick={() => load()}>Try again</Button>}>The history could not be loaded: {error}</Notice>}
      {!entries && !error && <SkeletonRows rows={8} />}
      {entries?.length === 0 && (
        <p className="no-match">{search || filter ? 'Nothing in the history matches.' : 'Nothing yet. Pushes, deletes and changes appear here from now on.'}</p>
      )}
      {days.map(({ day, list }) => (
        <section key={day} className="day">
          <h2>{day}</h2>
          <ul className="activity">{list.map((e) => <Entry key={e.id} entry={e} />)}</ul>
        </section>
      ))}
      {more && <div><Button busy={isLoading} onClick={() => load(entries.at(-1).id)}>Show older</Button></div>}
    </Shell>
  );
}

export default Activity;
