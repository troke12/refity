import { useCallback, useEffect, useState } from 'react';
import { Download } from 'lucide-react';
import { backupsAPI } from '../services/api';
import { formatBytes } from '../utils/formatBytes';
import { formatDate, timeAgo } from '../utils/formatDate';
import { errorMessage, plural } from '../utils/image';
import { nextOccurrence, timeOf } from '../utils/clock';
import { Button, Command, IconButton, Notice, SkeletonRows } from '../components/ui';
import { useFeedback } from '../components/Feedback';
import Shell from '../components/Shell';

function Settings({ settings, onSaved }) {
  const { toast } = useFeedback();
  const [enabled, setEnabled] = useState(settings.enabled);
  const [time, setTime] = useState(settings.next_run_at ? timeOf(settings.next_run_at) : '03:00');
  const [keep, setKeep] = useState(String(settings.keep));
  const [error, setError] = useState('');
  const [isSaving, setIsSaving] = useState(false);
  const isChanged = enabled !== settings.enabled || keep !== String(settings.keep) || (enabled && time !== (settings.next_run_at ? timeOf(settings.next_run_at) : ''));

  const save = async (e) => {
    e.preventDefault();
    setIsSaving(true);
    setError('');
    try {
      await backupsAPI.save({ enabled, keep: Number(keep), ...(enabled && { next_run_at: nextOccurrence(time).toISOString() }) });
      toast(enabled ? 'Backup settings saved.' : 'Daily backups are off.');
      await onSaved();
    } catch (err) {
      setError(errorMessage(err));
    } finally {
      setIsSaving(false);
    }
  };

  return (
    <form className="settings" onSubmit={save}>
      <h2>Schedule</h2>
      <label className="checkbox"><input type="checkbox" checked={enabled} onChange={(e) => setEnabled(e.target.checked)} /><span>Back up every day</span></label>
      {enabled && (
        <label className="field">
          <span>At, in your time</span>
          <input type="time" required className="input input-short" value={time} onChange={(e) => setTime(e.target.value)} />
        </label>
      )}
      <label className="field">
        <span>Backups to keep</span>
        <input type="number" min="1" max="90" required className="input input-short" value={keep} onChange={(e) => setKeep(e.target.value)} />
        <small>The oldest ones beyond this are deleted.</small>
      </label>
      {error && <small className="is-error" role="alert">{error}</small>}
      <div className="settings-foot">
        <Button type="submit" variant={isChanged ? 'primary' : 'quiet'} busy={isSaving} disabled={!isChanged}>Save</Button>
        {settings.next_run_at && <small>Next one {formatDate(settings.next_run_at)}</small>}
      </div>
    </form>
  );
}

function Backups() {
  const { toast } = useFeedback();
  const [state, setState] = useState(null);
  const [error, setError] = useState('');
  const [isStarting, setIsStarting] = useState(false);

  const load = useCallback(() => backupsAPI.get()
    .then((r) => { setState(r); setError(''); })
    .catch((e) => setError(errorMessage(e))), []);
  useEffect(() => { load(); }, [load]);

  const running = Boolean(state?.running);
  useEffect(() => {
    if (!running) return undefined;
    const timer = setInterval(load, 2000);
    return () => clearInterval(timer);
  }, [running, load]);

  const start = async () => {
    setIsStarting(true);
    try {
      await backupsAPI.start();
      await load();
    } catch (e) {
      toast(errorMessage(e), { error: true });
    }
    setIsStarting(false);
  };

  const download = async (name) => {
    try {
      const url = URL.createObjectURL(await backupsAPI.download(name));
      const link = document.createElement('a');
      link.href = url;
      link.download = name;
      link.click();
      setTimeout(() => URL.revokeObjectURL(url), 10000);
    } catch {
      toast(`${name} could not be downloaded. Try again when the storage answers.`, { error: true });
    }
  };

  const last = state?.last;
  return (
    <Shell
      title="Backups"
      summary="Copies of the database, kept next to your images: accounts, tokens, settings, push dates and the history."
      actions={state && <Button variant="primary" busy={running || isStarting} onClick={start}>{running ? 'Backing up' : 'Back up now'}</Button>}
    >
      {error && <Notice action={<Button size="small" onClick={load}>Try again</Button>}>The backups could not be loaded: {error}</Notice>}
      {!state && !error && <SkeletonRows />}
      {state && (
        <div className="cleanup">
          <div className="stack">
            {last?.error && <Notice>The last backup failed {timeAgo(last.at)}: {last.error}. Refity tries again within the hour.</Notice>}
            {state.files_error && <Notice kind="warning">{state.files_error}, so the stored backups cannot be listed right now.</Notice>}
            {!state.files_error && state.files.length === 0 && (
              <div className="empty">
                <h2>No backups yet</h2>
                <p>{state.settings.enabled ? `The first one is made ${formatDate(state.settings.next_run_at)}, or right now if you like.` : 'Daily backups are off. Switch them on, or make one now.'}</p>
              </div>
            )}
            {state.files.length > 0 && (
              <div className="table-frame">
                <table className="table">
                  <thead><tr><th>{plural(state.files.length, 'backup')}</th><th className="num">Size</th><th><span className="sr-only">Actions</span></th></tr></thead>
                  <tbody>
                    {state.files.map((f) => (
                      <tr key={f.name}>
                        <td><strong>{formatDate(f.created_at)}</strong><small className="cell-note">{timeAgo(f.created_at)}</small></td>
                        <td className="num">{formatBytes(f.size)}</td>
                        <td className="actions"><IconButton label={`Download the backup of ${formatDate(f.created_at)}`} icon={Download} onClick={() => download(f.name)} /></td>
                      </tr>
                    ))}
                  </tbody>
                </table>
              </div>
            )}
            <section className="block restore">
              <h2>Restore a backup</h2>
              <p>On the server, in the folder with docker-compose.yml. It also works on a new server that has only the .env file. The current database is kept under another name. If your docker-compose.yml calls the service <code>refity-backend</code>, use that name instead of <code>backend</code>.</p>
              <Command text="docker compose stop backend" />
              <Command text="docker compose run --rm backend ./server restore latest" />
              <Command text="docker compose up -d" />
              <p className="muted">To pick an older one, list them with <code>./server backups</code> and give its name instead of <code>latest</code>.</p>
            </section>
          </div>
          <aside><Settings key={JSON.stringify(state.settings)} settings={state.settings} onSaved={load} /></aside>
        </div>
      )}
    </Shell>
  );
}

export default Backups;
