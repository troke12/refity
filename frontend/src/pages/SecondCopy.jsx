import { useCallback, useEffect, useState } from 'react';
import { copyAPI } from '../services/api';
import { formatBytes } from '../utils/formatBytes';
import { formatDate, timeAgo } from '../utils/formatDate';
import { errorMessage, plural } from '../utils/image';
import { nextOccurrence, timeOf } from '../utils/clock';
import { Button, Command, Notice, SkeletonRows } from '../components/ui';
import { useFeedback } from '../components/Feedback';
import Shell from '../components/Shell';

const POLL_MS = 1500;

function Settings({ settings, running, onSaved }) {
  const { toast } = useFeedback();
  const initial = {
    enabled: settings.enabled,
    host: settings.host,
    port: settings.port,
    username: settings.username,
    password: '',
    keep_days: String(settings.keep_days),
    time: settings.next_run_at ? timeOf(settings.next_run_at) : '04:00',
  };
  const [form, setForm] = useState(initial);
  const [error, setError] = useState('');
  const [isSaving, setIsSaving] = useState(false);
  const set = (key) => (e) => setForm({ ...form, [key]: e.target.type === 'checkbox' ? e.target.checked : e.target.value });
  const isChanged = Object.keys(form).some((k) => form[k] !== initial[k]);
  const keepsPassword = settings.has_password && ['host', 'port', 'username'].every((k) => form[k].trim() === settings[k]);

  const save = async (e) => {
    e.preventDefault();
    setIsSaving(true);
    setError('');
    try {
      const { time, ...rest } = form;
      await copyAPI.save({ ...rest, keep_days: Number(form.keep_days), ...(form.enabled && { next_run_at: nextOccurrence(time).toISOString() }) });
      toast(form.enabled ? 'Connected. The copy is made every day.' : 'The daily copy is off.');
      await onSaved();
    } catch (err) {
      setError(errorMessage(err));
    } finally {
      setIsSaving(false);
    }
  };

  return (
    <form className="settings" onSubmit={save}>
      <h2>Second storage</h2>
      <label className="checkbox"><input type="checkbox" checked={form.enabled} onChange={set('enabled')} /><span>Copy every day</span></label>
      {form.enabled && (
        <>
          <label className="field">
            <span>SFTP server</span>
            <input className="input" required value={form.host} onChange={set('host')} autoCapitalize="none" spellCheck="false" />
            <small>Best with another provider or in another place than the first.</small>
          </label>
          <label className="field">
            <span>Port</span>
            <input type="number" min="1" max="65535" className="input input-short" required value={form.port} onChange={set('port')} />
          </label>
          <label className="field">
            <span>User name</span>
            <input className="input" required value={form.username} onChange={set('username')} autoComplete="off" autoCapitalize="none" spellCheck="false" />
          </label>
          <label className="field">
            <span>Password</span>
            <input type="password" className="input" required={!keepsPassword} value={form.password} onChange={set('password')} autoComplete="new-password" placeholder={keepsPassword ? 'Saved' : ''} />
          </label>
          <label className="field">
            <span>At, in your time</span>
            <input type="time" required className="input input-short" value={form.time} onChange={set('time')} />
          </label>
          <label className="field">
            <span>Keep deleted images for, in days</span>
            <input type="number" min="1" max="3650" required className="input input-short" value={form.keep_days} onChange={set('keep_days')} />
            <small>Images you delete here stay in the copy that long.</small>
          </label>
        </>
      )}
      {error && <small className="is-error" role="alert">{error}</small>}
      <div className="settings-foot">
        <Button type="submit" variant={isChanged ? 'primary' : 'quiet'} busy={isSaving} disabled={!isChanged || running}>{form.enabled ? 'Connect and save' : 'Save'}</Button>
        {settings.next_run_at && <small>Next one {formatDate(settings.next_run_at)}</small>}
      </div>
      {settings.enabled && settings.fingerprint && <small className="muted fingerprint">Key of the server: <code>{settings.fingerprint}</code></small>}
    </form>
  );
}

function Running({ status }) {
  const isCopying = status.stage === 'copying';
  return (
    <div className="run-progress" role="status">
      <strong>{{ copying: 'Copying', deleting: 'Deleting old files from the copy' }[status.stage] || 'Comparing the two storages'}</strong>
      <progress {...(isCopying && { value: status.bytes_done, max: status.bytes || 1 })} aria-label="Copied" />
      {isCopying && <span className="muted">{formatBytes(status.bytes_done)} of {formatBytes(status.bytes)}, {status.files_done.toLocaleString('en')} of {plural(status.files, 'file')}</span>}
      {status.current && <code className="current-file">{status.current}</code>}
    </div>
  );
}

function Summary({ settings, status }) {
  if (!status.finished_at) {
    return (
      <div className="run-empty">
        <h2>{settings.enabled ? 'No copy yet' : 'Your images are in one place only'}</h2>
        <p>{settings.enabled
          ? 'The first copy takes the longest, since everything has to be transferred. After that only new files are.'
          : 'If that storage is lost, so are the images. Enter a second SFTP server, and Refity keeps a complete copy of all images and database backups there.'}
        </p>
      </div>
    );
  }
  return (
    <>
      {status.error && <Notice kind="warning">The last run {timeAgo(status.finished_at)} is not complete: {status.error}</Notice>}
      <dl className="facts-row">
        <div><dt>Complete as of</dt><dd title={formatDate(status.complete_at)}>{status.complete_at ? timeAgo(status.complete_at) : 'Not yet'}</dd></div>
        {status.total_files > 0 && <div><dt>In your storage</dt><dd>{formatBytes(status.total_bytes)} in {plural(status.total_files, 'file')}</dd></div>}
        <div><dt>Transferred last time</dt><dd>{status.files_done > 0 ? `${formatBytes(status.bytes_done)} in ${plural(status.files_done, 'file')}` : 'Nothing new'}</dd></div>
      </dl>
    </>
  );
}

function SecondCopy() {
  const { toast } = useFeedback();
  const [state, setState] = useState(null);
  const [error, setError] = useState('');
  const [isBusy, setIsBusy] = useState(false);

  const load = useCallback(() => copyAPI.get()
    .then((r) => { setState(r); setError(''); })
    .catch((e) => setError(errorMessage(e))), []);
  useEffect(() => { load(); }, [load]);

  const running = Boolean(state?.status.running);
  useEffect(() => {
    if (!running) return undefined;
    const timer = setInterval(load, POLL_MS);
    return () => clearInterval(timer);
  }, [running, load]);

  const act = async (what) => {
    setIsBusy(true);
    try {
      await copyAPI[what]();
      await load();
    } catch (e) {
      toast(errorMessage(e), { error: true });
    }
    setIsBusy(false);
  };

  return (
    <Shell
      title="Second copy"
      summary="A complete copy of all images and database backups on another storage, brought up to date every day."
      actions={state?.settings.enabled && (running
        ? <Button busy={isBusy} onClick={() => act('stop')}>Stop</Button>
        : <Button variant="primary" busy={isBusy} onClick={() => act('start')}>Copy now</Button>)}
    >
      {error && <Notice action={<Button size="small" onClick={load}>Try again</Button>}>The state of the copy could not be loaded: {error}</Notice>}
      {!state && !error && <SkeletonRows />}
      {state && (
        <div className="cleanup">
          <div className="stack">
            {running ? <Running status={state.status} /> : <Summary settings={state.settings} status={state.status} />}
            <section className="block restore">
              <h2>If the first storage is lost</h2>
              <p>The copy has the same layout, so Refity can work with it as it is. Enter the second server in the <code>.env</code> file as <code>FTP_HOST</code>, <code>FTP_PORT</code>, <code>FTP_USERNAME</code> and <code>FTP_PASSWORD</code>, then start again:</p>
              <Command text="docker compose up -d" />
              <p>If the server Refity ran on is gone too, bring back the database first:</p>
              <Command text="docker compose run --rm backend ./server restore latest" />
              <p className="muted">Then set up a new second storage here. The settings still name the old one.</p>
            </section>
          </div>
          <aside><Settings key={JSON.stringify(state.settings)} settings={state.settings} running={running} onSaved={load} /></aside>
        </div>
      )}
    </Shell>
  );
}

export default SecondCopy;
