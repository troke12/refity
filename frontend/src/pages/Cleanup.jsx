import { useEffect, useRef, useState } from 'react';
import { maintenanceAPI } from '../services/api';
import { formatBytes } from '../utils/formatBytes';
import { formatDate } from '../utils/formatDate';
import { errorMessage, plural } from '../utils/image';
import { Button, Notice, SkeletonRows } from '../components/ui';
import { useFeedback } from '../components/Feedback';
import CleanupLog from '../components/CleanupLog';
import CleanupSchedule from '../components/CleanupSchedule';
import Shell from '../components/Shell';
import TagRules from '../components/TagRules';

const POLL_MS = 1500;

const withUnused = (repositories) => (repositories || [])
  .filter((r) => r.expired_images + r.unused_blobs + r.unused_manifests > 0)
  .sort((a, b) => b.unused_bytes - a.unused_bytes);

function Progress({ status }) {
  const { repositories_done: done, repositories_total: total, current, deleting, options } = status;
  const files = status.objects_total || 0;
  return (
    <div className="run-progress">
      <p aria-live="polite">
        {deleting ? 'Deleting from' : 'Checking'} <strong>{current || 'the registry'}</strong>
        {!deleting && options.remove && <span className="muted"> Only unused files are deleted.</span>}
      </p>
      <progress value={done + (deleting && files ? status.objects_done / files : 0)} max={total || 1} aria-label="Repositories done" />
      <small>
        {done} of {plural(total, 'repository', 'repositories')} done
        {deleting && files > 0 && `, ${status.objects_done || 0} of ${plural(files, 'file')} deleted here`}
      </small>
    </div>
  );
}

function Log({ status }) {
  if (status.log.length === 0) return null;
  return <CleanupLog key={status.started_at} lines={status.log} remove={status.options.remove} startedAt={status.started_at} />;
}

function Result({ status }) {
  const { options } = status;
  const bytes = options.remove ? status.removed_bytes : status.unused_bytes;
  const parts = options.remove
    ? [[status.removed_tags, 'old tag'], [status.removed_blobs, 'layer'], [status.removed_manifests, 'manifest']]
    : [[status.expired_images, 'old image'], [status.expired_tags, 'tag'], [status.unused_blobs, 'layer'], [status.unused_manifests, 'manifest']];
  const nothing = parts.every(([n]) => n === 0);
  const repositories = status.repositories || [];
  const failed = repositories.filter((r) => r.error);
  const affected = withUnused(repositories);
  const largest = Math.max(1, ...affected.map((r) => r.blob_bytes));

  return (
    <>
      <div className="result-head">
        <h2>
          {nothing && 'Nothing to clean up'}
          {!nothing && (options.remove ? `Freed ${formatBytes(bytes)}` : `${formatBytes(bytes)} can be freed`)}
        </h2>
        <p>
          {!nothing && `${parts.filter(([n]) => n > 0).map(([n, what]) => plural(n, what)).join(', ')}. `}
          {options.remove ? 'Cleaned' : 'Checked'} {formatDate(status.finished_at)}
          {options.untagged && ', untagged images included'}.
        </p>
      </div>
      {status.interrupted && <Notice kind="warning">The run stopped before every repository was done. Start it again.</Notice>}
      {failed.length > 0 && (
        <Notice kind="warning">
          <strong>{plural(failed.length, 'repository', 'repositories')} skipped to be safe.</strong>
          <ul>{failed.map((r) => <li key={r.repository}>{r.repository}: {r.error}</li>)}</ul>
        </Notice>
      )}
      <Log status={status} />
      {affected.length > 0 && (
        <>
          <ul className="reclaim">
            {affected.map((r) => (
              <li key={r.repository}>
                <div className="reclaim-line">
                  <strong>{r.repository}</strong>
                  <span><b>{formatBytes(r.unused_bytes)}</b> of {formatBytes(r.blob_bytes)}</span>
                </div>
                <div className="reclaim-bar" style={{ width: `${Math.max(4, (r.blob_bytes / largest) * 100)}%` }} aria-hidden="true">
                  <div style={{ flexGrow: r.blob_bytes - r.unused_bytes }} />
                  <div className="is-unused" style={{ flexGrow: r.unused_bytes }} />
                </div>
                {r.expired_tags?.length > 0 && (
                  <details>
                    <summary>{plural(r.expired_tags.length, 'old tag')}</summary>
                    <ul className="tag-list">{r.expired_tags.map((t) => <li key={t}>{t}</li>)}</ul>
                  </details>
                )}
              </li>
            ))}
          </ul>
          <p className="legend"><i /> Stays <i className="is-unused" /> {options.remove ? 'Deleted' : 'Will be deleted'}</p>
        </>
      )}
    </>
  );
}

function Cleanup() {
  const { confirm, toast } = useFeedback();
  const [status, setStatus] = useState(null);
  const [policy, setPolicy] = useState(null);
  const [untagged, setUntagged] = useState(false);
  const [error, setError] = useState('');
  const [isStarting, setIsStarting] = useState(false);

  const running = Boolean(status?.running);
  const log = useRef([]);
  if (status) log.current = status.log;

  useEffect(() => {
    Promise.all([maintenanceAPI.gcStatus(), maintenanceAPI.tagPolicy()])
      .then(([s, p]) => { setStatus(s); setPolicy(p); setUntagged(Boolean(s.options.untagged)); })
      .catch((e) => setError(`The cleanup could not be loaded: ${errorMessage(e)}`));
  }, []);

  useEffect(() => {
    if (!running) return undefined;
    const timer = setInterval(async () => {
      try {
        const have = log.current;
        const next = await maintenanceAPI.gcStatus(have.at(-1)?.n);
        next.log = [...have, ...next.log];
        log.current = next.log;
        setStatus(next);
        setError('');
        if (!next.running && next.options.remove) toast(`Cleanup finished, freed ${formatBytes(next.removed_bytes)}.`);
      } catch {
        setError('No contact with the server, still trying.');
      }
    }, POLL_MS);
    return () => clearInterval(timer);
  }, [running, toast]);

  const start = async (remove) => {
    const affected = withUnused(status.repositories);
    if (remove) {
      const yes = await confirm({
        title: `Delete ${formatBytes(status.unused_bytes)}`,
        body: (
          <>
            {status.expired_tags > 0 && <p>This deletes <strong>{plural(status.expired_images, 'old image')} with {plural(status.expired_tags, 'tag')}</strong>. They can no longer be pulled.</p>}
            {untagged && <p>It includes images that no tag points at. Anything that pulls them by digest will fail.</p>}
            <p>Files are deleted from {plural(affected.length, 'repository', 'repositories')}. All others are checked and stay as they are.</p>
            <ul className="tag-list">{affected.map((r) => <li key={r.repository}>{r.repository} <span className="muted">{formatBytes(r.unused_bytes)}</span></li>)}</ul>
            <p>This cannot be undone: a cleanup does not use the trash.</p>
          </>
        ),
        confirmLabel: 'Delete',
      });
      if (!yes) return;
    }
    setIsStarting(true);
    setError('');
    try {
      setStatus(await maintenanceAPI.startGC({ remove, untagged }));
    } catch (e) {
      setError(errorMessage(e));
    } finally {
      setIsStarting(false);
    }
  };

  const finished = Boolean(status?.finished_at) && !running;
  const isPreview = finished && !status.options.remove && !status.options.repository;
  // Only what a preview with the same settings has shown can be deleted.
  const isCurrent = isPreview && status.options.untagged === untagged
    && JSON.stringify(status.options.policy) === JSON.stringify(policy);
  const canDelete = isCurrent && status.expired_images + status.unused_blobs + status.unused_manifests > 0;

  return (
    <Shell title="Cleanup" summary="Delete old images, and layers that no image uses any more.">
      {!status && !error && <SkeletonRows />}
      {!status && error && <Notice>{error}</Notice>}
      {status && policy && (
        <div className="cleanup">
          <section className="run" aria-label="Preview and delete">
            <div className="run-controls">
              <Button variant={canDelete ? 'quiet' : 'primary'} busy={isStarting && !canDelete} disabled={running || isStarting} onClick={() => start(false)}>
                {isCurrent ? 'Preview again' : 'Preview cleanup'}
              </Button>
              {canDelete && <Button variant="danger" busy={isStarting} onClick={() => start(true)}>Delete {formatBytes(status.unused_bytes)}</Button>}
              <label className="checkbox">
                <input type="checkbox" checked={untagged} onChange={(e) => setUntagged(e.target.checked)} disabled={running} />
                <span>Include images without a tag</span>
              </label>
            </div>
            <div className="run-body">
              {error && <Notice>{error}</Notice>}
              {isPreview && !isCurrent && <Notice kind="warning">The settings changed since this preview. Run it again before you delete.</Notice>}
              {running && <><Progress status={status} /><Log status={status} /></>}
              {finished && <Result status={status} />}
              {!running && !finished && (
                <div className="run-empty">
                  <h2>See what a cleanup would delete</h2>
                  <p>A preview reads every image in the registry and changes nothing. It can take a few minutes, and you can leave this page. Images pushed or pulled within the last 24 hours and everything in the trash always stay.</p>
                </div>
              )}
            </div>
          </section>
          <aside>
            <TagRules policy={policy} onSaved={setPolicy} disabled={running} />
            <CleanupSchedule />
          </aside>
        </div>
      )}
    </Shell>
  );
}

export default Cleanup;
