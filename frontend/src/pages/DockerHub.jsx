import { useCallback, useEffect, useState } from 'react';
import { Link } from 'react-router-dom';
import { dockerHubAPI } from '../services/api';
import { errorMessage, registryHost } from '../utils/image';
import { Button, Command, Notice, SkeletonRows } from '../components/ui';
import { useFeedback } from '../components/Feedback';
import Shell from '../components/Shell';

function Settings({ settings, onSaved }) {
  const { toast } = useFeedback();
  const [form, setForm] = useState({ enabled: settings.enabled, group: settings.group, username: settings.username, password: '', unused_days: String(settings.unused_days) });
  const [error, setError] = useState('');
  const [isSaving, setIsSaving] = useState(false);
  const set = (key) => (e) => setForm({ ...form, [key]: e.target.type === 'checkbox' ? e.target.checked : e.target.value });
  const isChanged = form.password !== '' || ['enabled', 'group', 'username', 'unused_days'].some((k) => String(form[k]) !== String(settings[k]));
  const keepsToken = settings.has_password && form.username.trim() === settings.username;

  const save = async (e) => {
    e.preventDefault();
    setIsSaving(true);
    setError('');
    try {
      await dockerHubAPI.save({ ...form, unused_days: Number(form.unused_days) });
      toast(form.enabled ? 'Images from Docker Hub are now kept here.' : 'The Docker Hub cache is off.');
      await onSaved();
    } catch (err) {
      setError(errorMessage(err));
    } finally {
      setIsSaving(false);
    }
  };

  return (
    <form className="settings" onSubmit={save}>
      <h2>Settings</h2>
      <label className="checkbox"><input type="checkbox" checked={form.enabled} onChange={set('enabled')} /><span>Keep images from Docker Hub</span></label>
      <label className="field">
        <span>Group</span>
        <input className="input" required value={form.group} onChange={set('group')} autoCapitalize="none" spellCheck="false" />
        <small>Must not hold images of your own.</small>
      </label>
      <label className="field">
        <span>Delete images not pulled for, in days</span>
        <input type="number" min="0" max="3650" required className="input input-short" value={form.unused_days} onChange={set('unused_days')} />
        <small>Happens in a <Link to="/cleanup">cleanup</Link>. 0 keeps them.</small>
      </label>
      <label className="field">
        <span>Docker Hub user name, optional</span>
        <input className="input" value={form.username} onChange={set('username')} autoComplete="off" autoCapitalize="none" spellCheck="false" />
        <small>Docker Hub allows more pulls with an account. Everybody who can pull here can then pull its private images too.</small>
      </label>
      {form.username.trim() && (
        <label className="field">
          <span>Access token</span>
          <input type="password" className="input" required={!keepsToken} value={form.password} onChange={set('password')} autoComplete="new-password" placeholder={keepsToken ? 'Saved' : ''} />
          <small>Create one with read access in your Docker Hub account settings.</small>
        </label>
      )}
      {error && <small className="is-error" role="alert">{error}</small>}
      <div className="settings-foot">
        <Button type="submit" variant={isChanged ? 'primary' : 'quiet'} busy={isSaving} disabled={!isChanged}>Save</Button>
      </div>
    </form>
  );
}

function DockerHub() {
  const [settings, setSettings] = useState(null);
  const [error, setError] = useState('');

  const load = useCallback(() => dockerHubAPI.get()
    .then((r) => { setSettings(r); setError(''); })
    .catch((e) => setError(errorMessage(e))), []);
  useEffect(() => { load(); }, [load]);

  const base = settings && `${registryHost()}/${settings.group}`;
  return (
    <Shell title="Docker Hub" summary="Pull public images through this registry. It fetches them once and keeps a copy, for when Docker Hub is down or limits your pulls.">
      {error && <Notice action={<Button size="small" onClick={load}>Try again</Button>}>The settings could not be loaded: {error}</Notice>}
      {!settings && !error && <SkeletonRows />}
      {settings && (
        <div className="cleanup">
          <div className="stack">
            {!settings.enabled && <Notice kind="warning">The cache is off. Switch it on, and the names below work.</Notice>}
            <section className="block restore">
              <h2>Pull through this registry</h2>
              <p>Put the address of this registry and the group in front of the name. Log in first, as for your own images.</p>
              <Command text={`docker pull ${base}/node:22-alpine`} />
              <Command text={`docker pull ${base}/grafana/grafana:latest`} />
              <p>The same in a Dockerfile, so builds stop depending on Docker Hub:</p>
              <Command text={`FROM ${base}/node:22-alpine`} />
            </section>
            <section className="block restore">
              <h2>When it asks Docker Hub</h2>
              <p>The first pull of an image fetches it from Docker Hub. After that Refity checks at most every 10 minutes whether the tag has moved, which does not count as a pull there, and downloads only what is new.</p>
              <p>If Docker Hub does not answer, refuses the pull or has deleted the tag, you get the stored copy.</p>
              <p><Link to={`/group/${encodeURIComponent(settings.group)}`}>Show the stored images</Link></p>
            </section>
          </div>
          <aside><Settings key={JSON.stringify(settings)} settings={settings} onSaved={load} /></aside>
        </div>
      )}
    </Shell>
  );
}

export default DockerHub;
