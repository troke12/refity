import { useState, useEffect } from 'react';
import { maintenanceAPI } from '../services/api';
import { formatBytes } from '../utils/formatBytes';
import { formatDate } from '../utils/formatDate';
import CleanupSchedule from './CleanupSchedule';
import TagRules from './TagRules';

const POLL_MS = 3000;

function StorageCleanup({ onCleaned }) {
  const [status, setStatus] = useState(null);
  const [policy, setPolicy] = useState(null);
  const [untagged, setUntagged] = useState(false);
  const [error, setError] = useState('');
  const [isStarting, setIsStarting] = useState(false);

  const running = Boolean(status?.running);

  useEffect(() => {
    maintenanceAPI.gcStatus().then(setStatus).catch(() => setError('Could not load the cleanup status.'));
    maintenanceAPI.tagPolicy().then(setPolicy).catch(() => setError('Could not load the tag rules.'));
  }, []);

  useEffect(() => {
    if (!running) return undefined;
    const timer = setInterval(async () => {
      try {
        const next = await maintenanceAPI.gcStatus();
        setStatus(next);
        setError('');
        if (!next.running && next.options.remove) onCleaned?.();
      } catch {
        setError('Lost contact with the server, still trying…');
      }
    }, POLL_MS);
    return () => clearInterval(timer);
  }, [running, onCleaned]);

  const start = async (remove) => {
    if (remove && !window.confirm(`Delete ${formatBytes(status.unused_bytes)} of data?${status.expired_tags > 0 ? `\n\nThis deletes ${status.expired_images} old images with ${status.expired_tags} tags. They can no longer be pulled.` : ''}${untagged ? '\n\nThis includes images that no tag points at. Anything still pulling them by digest will fail.' : ''}\n\nThis cannot be undone.`)) {
      return;
    }
    setIsStarting(true);
    setError('');
    try {
      setStatus(await maintenanceAPI.startGC({ remove, untagged }));
    } catch (e) {
      setError(e.response?.data?.errors?.[0]?.message || e.message);
    } finally {
      setIsStarting(false);
    }
  };

  const finished = status?.finished_at && !running;
  // Only what a preview with the same settings has shown can be deleted.
  const canDelete = finished && !status.options.remove && !status.options.repository
    && status.options.untagged === untagged && JSON.stringify(status.options.policy) === JSON.stringify(policy)
    && status.expired_images + status.unused_blobs + status.unused_manifests > 0;
  const failed = (status?.repositories || []).filter((r) => r.error);
  const affected = (status?.repositories || [])
    .filter((r) => r.expired_images + r.unused_blobs + r.unused_manifests > 0)
    .sort((a, b) => b.unused_bytes - a.unused_bytes);

  return (
    <div className="card mt-4">
      <div className="card-header">
        <h5>
          <i className="bi bi-recycle"></i>
          Storage cleanup
        </h5>
        <small>Delete old images and layers that no image uses any more</small>
      </div>
      <div className="card-body">
        {policy && <TagRules policy={policy} onSaved={setPolicy} disabled={running} />}

        <div className="d-flex flex-wrap align-items-center gap-3">
          <button type="button" className="btn btn-outline-primary" onClick={() => start(false)} disabled={running || isStarting}>
            Preview
          </button>
          <button type="button" className="btn btn-danger" onClick={() => start(true)} disabled={!canDelete || isStarting}>
            Delete unused data
          </button>
          <div className="form-check mb-0">
            <input
              id="gc-untagged"
              type="checkbox"
              className="form-check-input"
              checked={untagged}
              onChange={(e) => setUntagged(e.target.checked)}
              disabled={running}
            />
            <label htmlFor="gc-untagged" className="form-check-label">Include untagged images</label>
          </div>
        </div>

        <div aria-live="polite" className="mt-3">
          {error && <p className="text-danger mb-2">{error}</p>}
          {running && (
            <p className="mb-0">
              {status.options.remove ? 'Deleting' : 'Checking'}: {status.repositories_done} of {status.repositories_total} repositories
              {status.current && ` (${status.current})`}
            </p>
          )}
          {finished && (
            <p className="mb-2">
              {status.options.remove
                ? `Deleted ${formatBytes(status.removed_bytes)}: ${status.removed_tags} old tags, ${status.removed_blobs} layers and ${status.removed_manifests} manifests.`
                : `Can be freed: ${formatBytes(status.unused_bytes)} in ${status.expired_images} old images (${status.expired_tags} tags), ${status.unused_blobs} layers and ${status.unused_manifests} manifests${status.options.untagged ? ', untagged images included' : ''}.`}
              {status.interrupted && ' The run was interrupted before it was complete.'}
              <small className="text-muted ms-2">{formatDate(status.finished_at)}</small>
            </p>
          )}
          {finished && failed.length > 0 && (
            <div className="text-danger mb-2">
              {failed.length === 1 ? '1 repository was' : `${failed.length} repositories were`} not fully checked, to be safe:
              <ul className="mb-0">
                {failed.map((r) => <li key={r.repository}>{r.repository}: {r.error}</li>)}
              </ul>
            </div>
          )}
          {finished && affected.length > 0 && (
            <div className="table-responsive">
              <table className="table table-sm mb-0">
                <thead>
                  <tr><th>Repository</th><th>Old tags</th><th>Unused</th><th>Stored before</th></tr>
                </thead>
                <tbody>
                  {affected.map((r) => (
                    <tr key={r.repository}>
                      <td data-label="Repository">{r.repository}</td>
                      <td data-label="Old tags">
                        {r.expired_tags ? (
                          <details>
                            <summary>{r.expired_tags.length}</summary>
                            <small className="text-break">{r.expired_tags.join(', ')}</small>
                          </details>
                        ) : 0}
                      </td>
                      <td data-label="Unused">{formatBytes(r.unused_bytes)}</td>
                      <td data-label="Stored before">{formatBytes(r.blob_bytes)}</td>
                    </tr>
                  ))}
                </tbody>
              </table>
            </div>
          )}
        </div>

        <CleanupSchedule />
      </div>
    </div>
  );
}

export default StorageCleanup;
