import { useMemo, useState } from 'react';
import { Link } from 'react-router-dom';
import { Folder, Trash2 } from 'lucide-react';
import { isAdmin } from '../services/api';
import { PAGE_SIZE, useListView } from '../hooks/useListView';
import { formatBytes } from '../utils/formatBytes';
import { formatDate, timeAgo } from '../utils/formatDate';
import { plural } from '../utils/image';
import { summarize } from './RepositoryTable';
import { ActionMenu, Pager, SortHeader } from './ui';
import DeleteGroupDialog from './DeleteGroupDialog';

const COLUMNS = {
  name: (g) => g.name,
  repositories: (g) => g.repositoryCount,
  tags: (g) => g.tagCount,
  size: (g) => g.size,
  pushed: (g) => g.pushed,
};
const textOf = (g) => g.name;

function GroupTable({ groups, onDeleted }) {
  const [deleting, setDeleting] = useState(null);
  const admin = isAdmin();
  const rows = useMemo(() => groups.map(({ name, repositories, ownTags = 0, failed }) => {
    const all = repositories.map((r) => summarize(name, r));
    return {
      name,
      failed,
      // Only tags pushed without a group, whose size and time are not listed.
      unknown: failed || (all.length === 0 && ownTags > 0),
      repositoryCount: all.length,
      tagCount: all.reduce((n, r) => n + r.tagCount, ownTags),
      size: all.reduce((n, r) => n + r.size, 0),
      pushed: all.reduce((latest, r) => (r.newest?.created_at > latest ? r.newest.created_at : latest), ''),
    };
  }), [groups]);
  const view = useListView(rows, { columns: COLUMNS, textOf, defaultSort: 'name' });

  return (
    <div>
      <div className="table-frame">
        <table className="table">
          <thead>
            <tr>
              <SortHeader view={view} column="name">Group</SortHeader>
              <SortHeader view={view} column="repositories" className="num wide">Repositories</SortHeader>
              <SortHeader view={view} column="tags" className="num wide">Tags</SortHeader>
              <SortHeader view={view} column="size" className="num wide" title="Sum over all tags. Layers that images share are counted more than once.">Size of tags</SortHeader>
              <SortHeader view={view} column="pushed" className="wide">Last push</SortHeader>
              {admin && <th><span className="sr-only">Actions</span></th>}
            </tr>
          </thead>
          <tbody>
            {view.visible.map((g) => (
              <tr key={g.name} className="is-link">
                <td>
                  <div className="identity">
                    <Folder className="group-icon" aria-hidden="true" />
                    <div>
                      <Link className="row-link" to={`/group/${encodeURIComponent(g.name)}`}>{g.name}</Link>
                      {g.failed
                        ? <small className="is-error">Could not be loaded</small>
                        : <small className="narrow">{plural(g.repositoryCount, 'repository', 'repositories')}, {plural(g.tagCount, 'tag')}{g.pushed && `, ${timeAgo(g.pushed)}`}</small>}
                    </div>
                  </div>
                </td>
                <td className="num wide">{g.failed ? '–' : g.repositoryCount.toLocaleString('en')}</td>
                <td className="num wide">{g.failed ? '–' : g.tagCount.toLocaleString('en')}</td>
                <td className="num wide">{g.unknown ? '–' : formatBytes(g.size)}</td>
                <td className="wide" title={g.pushed ? formatDate(g.pushed) : undefined}>{g.unknown ? '–' : g.pushed ? timeAgo(g.pushed) : 'Never'}</td>
                {admin && (
                  <td className="actions">
                    <ActionMenu
                      label={`Actions for ${g.name}`}
                      items={[{ label: 'Delete group', hint: 'With all its repositories', icon: Trash2, danger: true, onSelect: () => setDeleting(g.name) }]}
                    />
                  </td>
                )}
              </tr>
            ))}
          </tbody>
        </table>
      </div>
      <Pager label="Group pages" page={view.page} pageSize={PAGE_SIZE} total={view.total} onPage={view.setPage} />
      {deleting && <DeleteGroupDialog group={deleting} onClose={(changed) => { setDeleting(null); if (changed) onDeleted(); }} />}
    </div>
  );
}

export default GroupTable;
