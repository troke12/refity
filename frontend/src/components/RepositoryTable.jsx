import { Link } from 'react-router-dom';
import { Trash2 } from 'lucide-react';
import { repositoriesAPI, trashAPI, isAdmin } from '../services/api';
import { formatBytes } from '../utils/formatBytes';
import { formatDate, timeAgo } from '../utils/formatDate';
import { errorMessage, plural } from '../utils/image';
import { PAGE_SIZE, useListView } from '../hooks/useListView';
import { ActionMenu, Pager, SortHeader } from './ui';
import { useFeedback } from './Feedback';
import DigestMark from './DigestMark';

export const repositoryLink = (group, name) => `/group/${encodeURIComponent(group)}/repository/${encodeURIComponent(name)}`;

// Images pushed without a group ("app:v1") share their name with a group. Their pages use this name, which
// no real repository can have.
export const UNGROUPED = '_';
export const fullNameOf = (group, name) => (name === UNGROUPED ? group : `${group}/${name}`);
export const titleOf = (name) => (name === UNGROUPED ? 'Images without a repository' : name);

const newestTag = (tags) => tags.reduce((a, b) => (!a || b.created_at > a.created_at ? b : a), null);

// What a delete dialog says about getting things back.
export const trashNote = async () => {
  try {
    const { days } = await trashAPI.list();
    return days > 0 ? `You can restore it from the trash for ${plural(days, 'day')}.` : 'The trash is off, so this cannot be undone.';
  } catch {
    return '';
  }
};

// Returns a function that asks, deletes and reports. It resolves to true when the repository is gone.
export function useDeleteRepository() {
  const { confirm, toast } = useFeedback();
  return async (fullName, tagCount) => {
    const note = await trashNote();
    const yes = await confirm({
      title: 'Delete repository',
      body: <p>This deletes <strong>{fullName}</strong> with {plural(tagCount, 'tag')}. Servers can no longer pull its images. {note}</p>,
      confirmLabel: 'Delete repository',
      typeToConfirm: fullName,
    });
    if (!yes) return false;
    try {
      await repositoriesAPI.delete(fullName);
      toast(`Deleted ${fullName}.`);
      return true;
    } catch (error) {
      toast(`${fullName} was not deleted: ${errorMessage(error)}`, { error: true });
      return false;
    }
  };
}

// What the tables show of a repository.
export const summarize = (group, { name, tags }) => {
  const list = tags ?? [];
  return {
    group,
    name,
    fullName: `${group}/${name}`,
    tagCount: list.length,
    size: list.reduce((sum, t) => sum + (t.size ?? 0), 0),
    newest: newestTag(list),
  };
};

const COLUMNS = {
  name: (r) => r.fullName,
  tags: (r) => r.tagCount,
  size: (r) => r.size,
  pushed: (r) => r.newest?.created_at ?? '',
};
const textOf = (r) => r.fullName;

export const useRepositoryView = (repositories) => useListView(repositories, { columns: COLUMNS, textOf, defaultSort: 'pushed' });

function RepositoryTable({ view, showGroup, onDeleted }) {
  const deleteRepository = useDeleteRepository();
  const admin = isAdmin();

  if (view.total === 0) return <p className="no-match">No repository matches “{view.search}”.</p>;
  return (
    <>
      <div className="table-frame">
        <table className="table">
          <thead>
            <tr>
              <SortHeader view={view} column="name">Repository</SortHeader>
              <SortHeader view={view} column="tags" className="num wide">Tags</SortHeader>
              <SortHeader view={view} column="size" className="num wide" title="Sum over all tags. Layers that images share are counted more than once.">Size of tags</SortHeader>
              <SortHeader view={view} column="pushed" className="wide">Last push</SortHeader>
              {admin && <th><span className="sr-only">Actions</span></th>}
            </tr>
          </thead>
          <tbody>
            {view.visible.map(({ group, name, fullName, tagCount, size, newest }) => (
              <tr key={fullName} className="is-link">
                <td>
                  <div className="identity">
                    <DigestMark digest={newest?.digest} />
                    <div>
                      <Link className="row-link" to={repositoryLink(group, name)}>{showGroup && <span className="in-group">{group}/</span>}{name}</Link>
                      <small className="narrow">{plural(tagCount, 'tag')}, {formatBytes(size)}{newest && `, ${timeAgo(newest.created_at)}`}</small>
                    </div>
                  </div>
                </td>
                <td className="num wide">{tagCount.toLocaleString('en')}</td>
                <td className="num wide">{formatBytes(size)}</td>
                <td className="wide" title={newest ? formatDate(newest.created_at) : undefined}>{newest ? timeAgo(newest.created_at) : 'Never'}</td>
                {admin && (
                  <td className="actions">
                    <ActionMenu
                      label={`Actions for ${fullName}`}
                      items={[{
                        label: 'Delete repository',
                        icon: Trash2,
                        danger: true,
                        onSelect: async () => { if (await deleteRepository(fullName, tagCount)) onDeleted(); },
                      }]}
                    />
                  </td>
                )}
              </tr>
            ))}
          </tbody>
        </table>
      </div>
      <Pager label="Repository pages" page={view.page} pageSize={PAGE_SIZE} total={view.total} onPage={view.setPage} />
    </>
  );
}

export default RepositoryTable;
