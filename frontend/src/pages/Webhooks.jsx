import { useCallback, useEffect, useState } from 'react';
import { Pause, Pencil, Play, Plus, Trash2 } from 'lucide-react';
import { webhooksAPI } from '../services/api';
import { formatDate, timeAgo } from '../utils/formatDate';
import { errorMessage } from '../utils/image';
import { ActionMenu, Button, Dialog, Notice, SkeletonRows } from '../components/ui';
import { useFeedback } from '../components/Feedback';
import Shell from '../components/Shell';

const EVENTS = [
  ['push', 'An image is pushed'],
  ['move', 'A tag is moved'],
  ['delete', 'Something is deleted'],
  ['problem', 'A problem: storage away, uploads stuck, cleanup or backup failed'],
  ['vulnerability', 'A new critical vulnerability is found in an image'],
];
const EVENT_NAMES = { push: 'pushes', move: 'moved tags', delete: 'deletes', problem: 'problems', vulnerability: 'vulnerabilities' };
const FORMATS = { json: 'JSON, for your own scripts', discord: 'Discord message', slack: 'Slack message' };
const toList = (text) => text.split(/[\s,]+/).filter(Boolean);

function WebhookDialog({ hook, onClose, onSaved }) {
  const [name, setName] = useState(hook?.name || '');
  const [url, setUrl] = useState('');
  const [format, setFormat] = useState(hook?.format || 'json');
  const [secret, setSecret] = useState('');
  const [events, setEvents] = useState(hook?.events || ['push']);
  const [repositories, setRepositories] = useState((hook?.repositories || ['*']).join(', '));
  const [error, setError] = useState('');
  const [isSaving, setIsSaving] = useState(false);

  const guess = (value) => {
    setUrl(value);
    if (/^https:\/\/(\w+\.)?discord(app)?\.com\/api\/webhooks\//.test(value)) setFormat('discord');
    if (value.startsWith('https://hooks.slack.com/')) setFormat('slack');
  };

  const submit = async () => {
    setIsSaving(true);
    setError('');
    const body = { name: name.trim(), url: url.trim(), format, events, repositories: toList(repositories), enabled: hook?.enabled ?? true };
    if (secret) body.secret = secret;
    try {
      await (hook ? webhooksAPI.update(hook.id, body) : webhooksAPI.create(body));
      onSaved();
    } catch (e) {
      setError(errorMessage(e));
      setIsSaving(false);
    }
  };

  return (
    <Dialog
      title={hook ? `Change ${hook.name}` : 'New webhook'}
      onClose={onClose}
      onSubmit={submit}
      footer={(
        <>
          <Button onClick={onClose}>Cancel</Button>
          <Button type="submit" variant="primary" busy={isSaving} disabled={!name.trim() || (!hook && !url.trim()) || events.length === 0}>{hook ? 'Save' : 'Create webhook'}</Button>
        </>
      )}
    >
      {error && <Notice>{error}</Notice>}
      <label className="field">
        <span>Name</span>
        <input className="input" value={name} onChange={(e) => setName(e.target.value)} placeholder="Deploy staging" data-autofocus autoComplete="off" />
      </label>
      <label className="field">
        <span>URL</span>
        <input className="input" value={url} onChange={(e) => guess(e.target.value)} placeholder={hook ? `Unchanged, on ${hook.host}` : 'https://'} autoComplete="off" spellCheck="false" />
        {hook && <small>The saved URL is not shown, because it often contains a secret.</small>}
      </label>
      <label className="field">
        <span>Send as</span>
        <select className="input" value={format} onChange={(e) => setFormat(e.target.value)}>
          {Object.entries(FORMATS).map(([key, label]) => <option key={key} value={key}>{label}</option>)}
        </select>
      </label>
      <fieldset className="choices">
        <legend>When</legend>
        {EVENTS.map(([key, label]) => (
          <label className="checkbox" key={key}>
            <input type="checkbox" checked={events.includes(key)} onChange={(e) => setEvents(e.target.checked ? [...events, key] : events.filter((x) => x !== key))} />
            <span>{label}</span>
          </label>
        ))}
      </fieldset>
      <label className="field">
        <span>For these repositories</span>
        <input className="input" value={repositories} onChange={(e) => setRepositories(e.target.value)} placeholder="*" autoComplete="off" spellCheck="false" />
        <small>mygroup/* is a whole group and * is everything. Problems are always sent.</small>
      </label>
      {format === 'json' && (
        <label className="field">
          <span>Secret, if the receiver checks one</span>
          <input className="input" value={secret} onChange={(e) => setSecret(e.target.value)} placeholder={hook?.has_secret ? 'Unchanged' : ''} autoComplete="off" spellCheck="false" />
          <small>Signs the body with HMAC-SHA256 in the header X-Refity-Signature-256.</small>
        </label>
      )}
    </Dialog>
  );
}

function Webhooks() {
  const { confirm, toast } = useFeedback();
  const [hooks, setHooks] = useState(null);
  const [error, setError] = useState('');
  const [editing, setEditing] = useState(null);
  const [testing, setTesting] = useState(null);

  const load = useCallback(() => webhooksAPI.list()
    .then((r) => { setHooks(r.webhooks); setError(''); })
    .catch((e) => setError(errorMessage(e))), []);
  useEffect(() => { load(); }, [load]);

  const attempt = async (request, done) => {
    try {
      await request();
      toast(done);
    } catch (e) {
      toast(errorMessage(e), { error: true });
    }
    await load();
  };

  const test = async (hook) => {
    setTesting(hook.id);
    await attempt(() => webhooksAPI.test(hook.id), `Test sent to ${hook.name}.`);
    setTesting(null);
  };

  const remove = async (hook) => {
    const yes = await confirm({ title: `Delete ${hook.name}`, body: <p>Nothing is sent to {hook.host} any more.</p>, confirmLabel: 'Delete webhook' });
    if (yes) attempt(() => webhooksAPI.delete(hook.id), `Deleted ${hook.name}.`);
  };

  const status = (hook) => {
    if (!hook.enabled) return <span className="muted">Paused</span>;
    if (!hook.last_at) return <span className="muted">Nothing sent yet</span>;
    if (hook.last_error) return <span className="is-error" title={hook.last_error}>Failed {timeAgo(hook.last_at)}</span>;
    return <span title={formatDate(hook.last_at)}>Delivered {timeAgo(hook.last_at)}</span>;
  };

  const create = <Button variant="primary" icon={Plus} onClick={() => setEditing('new')}>New webhook</Button>;
  return (
    <Shell title="Webhooks" summary="Refity calls a URL when something happens: to deploy a new image, or to tell your team." actions={hooks?.length > 0 && create}>
      {error && <Notice action={<Button size="small" onClick={load}>Try again</Button>}>The webhooks could not be loaded: {error}</Notice>}
      {!hooks && !error && <SkeletonRows rows={3} />}
      {hooks?.length === 0 && (
        <div className="empty">
          <h2>No webhooks yet</h2>
          <p>Point one at your deploy script to update a server right after a push, or at a Discord or Slack channel to hear about pushes and problems.</p>
          <div>{create}</div>
        </div>
      )}
      {hooks?.length > 0 && (
        <div className="table-frame">
          <table className="table">
            <thead><tr><th>Name</th><th className="wide">When</th><th className="wide">Repositories</th><th className="wide">Last call</th><th><span className="sr-only">Actions</span></th></tr></thead>
            <tbody>
              {hooks.map((h) => (
                <tr key={h.id}>
                  <td>
                    <strong className="tag-name">{h.name}</strong>
                    <small className="cell-note">{h.host}</small>
                    <small className="narrow">{status(h)}</small>
                  </td>
                  <td className="wide">{h.events.map((e) => EVENT_NAMES[e]).join(', ')}</td>
                  <td className="wide patterns">{h.repositories.includes('*') ? 'All' : h.repositories.join(', ')}</td>
                  <td className="wide">{status(h)}{h.enabled && h.last_error && <small className="cell-note">{h.last_error}</small>}</td>
                  <td className="actions">
                    <Button size="small" busy={testing === h.id} onClick={() => test(h)} aria-label={`Send a test to ${h.name}`}>Test</Button>
                    <ActionMenu
                      label={`Actions for ${h.name}`}
                      items={[
                        { label: 'Change', icon: Pencil, onSelect: () => setEditing(h) },
                        {
                          label: h.enabled ? 'Pause' : 'Resume',
                          icon: h.enabled ? Pause : Play,
                          onSelect: () => attempt(() => webhooksAPI.update(h.id, { name: h.name, format: h.format, events: h.events, repositories: h.repositories, enabled: !h.enabled }), `${h.enabled ? 'Paused' : 'Resumed'} ${h.name}.`),
                        },
                        { label: 'Delete webhook', icon: Trash2, danger: true, onSelect: () => remove(h) },
                      ]}
                    />
                  </td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      )}
      {editing && (
        <WebhookDialog
          hook={editing === 'new' ? null : editing}
          onClose={() => setEditing(null)}
          onSaved={() => { toast('Webhook saved. Send a test to check it.'); setEditing(null); load(); }}
        />
      )}
    </Shell>
  );
}

export default Webhooks;
