import { useCallback, useEffect, useMemo, useState } from 'react';
import { Plus, RefreshCw } from 'lucide-react';
import { dashboardAPI, ftpAPI, groupsAPI, isAdmin } from '../services/api';
import { formatBytes } from '../utils/formatBytes';
import { errorMessage, plural, registryHost } from '../utils/image';
import { Button, Command, Notice, SearchField, SkeletonRows } from '../components/ui';
import { useFeedback } from '../components/Feedback';
import CreateGroupDialog from '../components/CreateGroupDialog';
import GroupTable from '../components/GroupTable';
import RecentPushes from '../components/RecentPushes';
import RepositoryTable, { summarize, useRepositoryView } from '../components/RepositoryTable';
import Shell from '../components/Shell';

const USAGE_REFRESH_MS = 2 * 60 * 1000;
// A queue this old means that the storage server is not accepting uploads.
const STUCK_UPLOAD_SECONDS = 10 * 60;

function StorageUsage() {
  const [usage, setUsage] = useState(null);

  useEffect(() => {
    let timer;
    const load = async () => {
      try {
        const next = await ftpAPI.getUsage();
        if (next.enabled === false) clearInterval(timer); // not a Hetzner box: there is nothing to show
        else setUsage(next);
      } catch {
        setUsage(null);
      }
    };
    timer = setInterval(load, USAGE_REFRESH_MS);
    load();
    return () => clearInterval(timer);
  }, []);

  if (!usage?.total_size) return null;
  const percent = Math.min(100, (usage.used_size / usage.total_size) * 100);
  return (
    <div className="usage">
      <span>Storage box</span>
      <div className={`meter ${percent > 90 ? 'is-full' : ''}`} role="img" aria-label={`${percent.toFixed(0)} percent used`}>
        <div style={{ width: `${percent}%` }} />
      </div>
      <span><strong>{formatBytes(usage.used_size)}</strong> of {formatBytes(usage.total_size)}</span>
    </div>
  );
}

function Health({ spool, corrupt }) {
  const stuck = spool?.pending > 0 && spool.oldest_age_seconds > STUCK_UPLOAD_SECONDS;
  return (
    <>
      {stuck && (
        <Notice kind="warning">
          <strong>{plural(spool.pending, 'upload')} ({formatBytes(spool.pending_bytes)}) cannot reach the storage server.</strong>{' '}
          Refity keeps them on its own disk and retries.{spool.last_error && ` Last error: ${spool.last_error}`}
        </Notice>
      )}
      {corrupt?.removed > 0 && (
        <Notice kind="warning">
          <details>
            <summary><strong>{plural(corrupt.removed, 'damaged layer')} had to be removed.</strong> Push the affected images again to restore them.</summary>
            <ul className="mono-list">{(corrupt.paths || []).map((p) => <li key={p}>{p}</li>)}</ul>
          </details>
        </Notice>
      )}
    </>
  );
}

function Dashboard() {
  const { toast } = useFeedback();
  const [data, setData] = useState(null);
  const [groups, setGroups] = useState(null);
  const [error, setError] = useState('');
  const [isRefreshing, setIsRefreshing] = useState(false);
  const [isCreating, setIsCreating] = useState(false);

  const load = useCallback(async () => {
    try {
      const summary = await dashboardAPI.get();
      const loaded = await Promise.all((summary.groups || []).map(async ({ name }) => {
        try {
          const { repositories, own_tags: ownTags } = await groupsAPI.getRepositories(name);
          return { name, repositories: repositories || [], ownTags };
        } catch {
          return { name, repositories: [], failed: true };
        }
      }));
      setData(summary);
      setGroups(loaded);
      setError('');
    } catch (e) {
      setError(errorMessage(e));
    }
  }, []);

  useEffect(() => {
    load();
  }, [load]);

  const refresh = async () => {
    setIsRefreshing(true);
    await load();
    setIsRefreshing(false);
  };

  const repositories = useMemo(() => (groups || []).flatMap((g) => g.repositories.map((r) => summarize(g.name, r))), [groups]);
  const view = useRepositoryView(repositories);

  return (
    <Shell
      title="Registry"
      summary={data && groups && (
        <>
          {plural(repositories.length, 'repository', 'repositories')} with{' '}
          {plural(data.total_images, 'tag')}, <span title="Layers that images share are counted more than once.">{formatBytes(data.total_size)} in total</span>
        </>
      )}
      actions={(
        <>
          <Button icon={RefreshCw} busy={isRefreshing} onClick={refresh}>Refresh</Button>
          {isAdmin() && <Button variant="primary" icon={Plus} onClick={() => setIsCreating(true)}>New group</Button>}
        </>
      )}
    >
      {error && <Notice action={<Button size="small" onClick={refresh}>Try again</Button>}>The registry could not be loaded: {error}</Notice>}
      {data && <Health spool={data.spool} corrupt={data.corrupt} />}
      {!groups && !error && <SkeletonRows />}
      {groups?.length === 0 && (
        <div className="empty">
          <h2>Push your first image</h2>
          <p>Tag an image with this registry&apos;s address and a group, then push it. The group and the repository are created for you.</p>
          <Command text={`docker login ${registryHost()}`} />
          <Command text={`docker tag my-app ${registryHost()}/my-group/my-app:v1`} />
          <Command text={`docker push ${registryHost()}/my-group/my-app:v1`} />
        </div>
      )}
      {groups?.length > 0 && (
        <>
          <div className="toolbar">
            <SearchField label="Find a repository" value={view.search} onChange={view.setSearch} />
            {view.query && <span className="muted" role="status">{plural(view.total, 'match', 'matches')}</span>}
            <StorageUsage />
          </div>
          {view.query
            ? <RepositoryTable view={view} showGroup onDeleted={load} />
            : (
              <div className="overview">
                <GroupTable groups={groups} onDeleted={load} />
                <RecentPushes repositories={repositories} />
              </div>
            )}
        </>
      )}
      {isCreating && (
        <CreateGroupDialog
          onClose={() => setIsCreating(false)}
          onCreated={(name) => { setIsCreating(false); toast(`Created group ${name}.`); load(); }}
        />
      )}
    </Shell>
  );
}

export default Dashboard;
