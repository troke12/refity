import { useCallback, useEffect, useState } from 'react';
import { useParams } from 'react-router-dom';
import { RefreshCw } from 'lucide-react';
import { groupsAPI } from '../services/api';
import { errorMessage, plural, registryHost } from '../utils/image';
import { Button, Command, Notice, SkeletonRows } from '../components/ui';
import RepositoryTable from '../components/RepositoryTable';
import Shell from '../components/Shell';

function GroupPage() {
  const { groupName: group } = useParams();
  const [repositories, setRepositories] = useState(null);
  const [error, setError] = useState('');
  const [isRefreshing, setIsRefreshing] = useState(false);

  const load = useCallback(async () => {
    try {
      setRepositories((await groupsAPI.getRepositories(group)).repositories || []);
      setError('');
    } catch (e) {
      setError(errorMessage(e));
    }
  }, [group]);

  useEffect(() => {
    setRepositories(null);
    load();
  }, [load]);

  const refresh = async () => {
    setIsRefreshing(true);
    await load();
    setIsRefreshing(false);
  };

  return (
    <Shell
      title={group}
      crumbs={[{ to: '/', label: 'Registry' }]}
      summary={repositories && plural(repositories.length, 'repository', 'repositories')}
      actions={<Button icon={RefreshCw} busy={isRefreshing} onClick={refresh}>Refresh</Button>}
    >
      {error && <Notice action={<Button size="small" onClick={refresh}>Try again</Button>}>This group could not be loaded: {error}</Notice>}
      {!repositories && !error && <SkeletonRows rows={4} />}
      {repositories?.length === 0 && (
        <div className="empty">
          <h2>This group is empty</h2>
          <p>Push an image with the group in its name to add a repository.</p>
          <Command text={`docker push ${registryHost()}/${group}/my-app:v1`} />
        </div>
      )}
      {repositories?.length > 0 && <RepositoryTable groups={[{ name: group, repositories }]} onDeleted={load} />}
    </Shell>
  );
}

export default GroupPage;
