import { useCallback, useEffect, useMemo, useState } from 'react';
import { Link, useNavigate, useParams } from 'react-router-dom';
import { RefreshCw, Trash2 } from 'lucide-react';
import { groupsAPI, isAdmin } from '../services/api';
import { PAGE_SIZE } from '../hooks/useListView';
import { errorMessage, plural, registryHost } from '../utils/image';
import { Button, Command, Notice, SearchField, SkeletonRows } from '../components/ui';
import DeleteGroupDialog from '../components/DeleteGroupDialog';
import RepositoryTable, { UNGROUPED, repositoryLink, summarize, useRepositoryView } from '../components/RepositoryTable';
import Shell from '../components/Shell';

const NONE = [];

function GroupPage() {
  const { groupName: group } = useParams();
  const navigate = useNavigate();
  const [data, setData] = useState(null);
  const [error, setError] = useState('');
  const [isRefreshing, setIsRefreshing] = useState(false);
  const [isDeleting, setIsDeleting] = useState(false);

  const load = useCallback(async () => {
    try {
      const { repositories, own_tags: ownTags, docker_hub: isDockerHub } = await groupsAPI.getRepositories(group);
      setData({ repositories: repositories || [], ownTags, isDockerHub });
      setError('');
    } catch (e) {
      setError(errorMessage(e));
    }
  }, [group]);

  useEffect(() => {
    setData(null);
    load();
  }, [load]);

  const refresh = async () => {
    setIsRefreshing(true);
    await load();
    setIsRefreshing(false);
  };

  const repositories = useMemo(() => data?.repositories.map((r) => summarize(group, r)) ?? NONE, [data, group]);
  const view = useRepositoryView(repositories);

  return (
    <Shell
      title={group}
      crumbs={[{ to: '/', label: 'Registry' }]}
      summary={data && `${plural(repositories.length, 'repository', 'repositories')} with ${plural(repositories.reduce((n, r) => n + r.tagCount, 0), 'tag')}`}
      actions={(
        <>
          <Button icon={RefreshCw} busy={isRefreshing} onClick={refresh}>Refresh</Button>
          {isAdmin() && <Button variant="delete" icon={Trash2} onClick={() => setIsDeleting(true)}>Delete group</Button>}
        </>
      )}
    >
      {error && <Notice action={<Button size="small" onClick={refresh}>Try again</Button>}>This group could not be loaded: {error}</Notice>}
      {!data && !error && <SkeletonRows rows={4} />}
      {data?.ownTags > 0 && (
        <Notice kind="warning">
          {plural(data.ownTags, 'tag')} in <strong>{group}</strong> {data.ownTags === 1 ? 'was' : 'were'} pushed without a group, so no repository lists {data.ownTags === 1 ? 'it' : 'them'}. <Link to={repositoryLink(group, UNGROUPED)}>Show {data.ownTags === 1 ? 'it' : 'them'}</Link>.
          Pulling <code>{registryHost()}/{group}</code> still works. Deleting this group deletes {data.ownTags === 1 ? 'it' : 'them'} too.
        </Notice>
      )}
      {data?.isDockerHub && <p className="page-note">Images from Docker Hub, stored when somebody pulls them. {isAdmin() && <Link to="/docker-hub">Settings</Link>}</p>}
      {data?.isDockerHub && repositories.length === 0 && (
        <div className="empty">
          <h2>No image has been pulled through here yet</h2>
          <p>Pull an image from Docker Hub with this registry in front of its name.</p>
          <Command text={`docker pull ${registryHost()}/${group}/alpine:latest`} />
        </div>
      )}
      {data && !data.isDockerHub && repositories.length === 0 && (
        <div className="empty">
          <h2>This group has no repositories</h2>
          <p>Push an image with the group in its name to add one.</p>
          <Command text={`docker push ${registryHost()}/${group}/my-app:v1`} />
        </div>
      )}
      {repositories.length > 0 && (
        <>
          {(repositories.length > PAGE_SIZE / 2 || view.query) && (
            <div className="toolbar">
              <SearchField label={`Find a repository in ${group}`} value={view.search} onChange={view.setSearch} />
              {view.query && <span className="muted" role="status">{plural(view.total, 'match', 'matches')}</span>}
            </div>
          )}
          <RepositoryTable view={view} onDeleted={load} />
        </>
      )}
      {isDeleting && (
        <DeleteGroupDialog
          group={group}
          onClose={async (changed) => {
            setIsDeleting(false);
            if (!changed) return;
            const { groups } = await groupsAPI.getAll().catch(() => ({}));
            if (groups && !groups.includes(group)) navigate('/');
            else load();
          }}
        />
      )}
    </Shell>
  );
}

export default GroupPage;
