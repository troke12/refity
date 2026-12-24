import { Link } from 'react-router-dom';
import { Trash2 } from 'lucide-react';
import { repositoriesAPI, isAdmin } from '../services/api';
import { formatBytes } from '../utils/formatBytes';
import { formatDate, timeAgo } from '../utils/formatDate';
import { errorMessage, plural } from '../utils/image';
import { ActionMenu } from './ui';
import { useFeedback } from './Feedback';
import DigestMark from './DigestMark';

export const repositoryLink = (group, name) => `/group/${encodeURIComponent(group)}/repository/${encodeURIComponent(name)}`;

const newestTag = (tags) => tags.reduce((a, b) => (!a || b.created_at > a.created_at ? b : a), null);

// Returns a function that asks, deletes and reports. It resolves to true when the repository is gone.
export function useDeleteRepository() {
  const { confirm, toast } = useFeedback();
  return async (fullName, tagCount) => {
    const yes = await confirm({
      title: 'Delete repository',
      body: <p>This deletes <strong>{fullName}</strong> with {plural(tagCount, 'tag')} and all of its files on the storage server. It cannot be undone.</p>,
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

function RepositoryTable({ groups, showGroups, onDeleted }) {
  const deleteRepository = useDeleteRepository();
  const admin = isAdmin();
  const columns = admin ? 5 : 4;

  return (
    <div className="table-frame">
      <table className="table">
        <thead>
          <tr>
            <th>Repository</th>
            <th className="num wide">Tags</th>
            <th className="num wide" title="Sum over all tags. Layers that images share are counted more than once.">Size of tags</th>
            <th className="wide">Last push</th>
            {admin && <th><span className="sr-only">Actions</span></th>}
          </tr>
        </thead>
        {groups.map((group) => (
          <tbody key={group.name}>
            {showGroups && (
              <tr className="group-row">
                <th colSpan={columns} scope="rowgroup">
                  <Link to={`/group/${encodeURIComponent(group.name)}`}>{group.name}</Link>
                  <span>{group.failed ? 'could not be loaded' : plural(group.repositories.length, 'repository', 'repositories')}</span>
                </th>
              </tr>
            )}
            {group.repositories.map((repo) => {
              const tags = repo.tags ?? [];
              const newest = newestTag(tags);
              const size = formatBytes(tags.reduce((sum, t) => sum + (t.size ?? 0), 0));
              const fullName = `${group.name}/${repo.name}`;
              return (
                <tr key={fullName} className="is-link">
                  <td>
                    <div className="identity">
                      <DigestMark digest={newest?.digest} />
                      <div>
                        <Link className="row-link" to={repositoryLink(group.name, repo.name)}>{repo.name}</Link>
                        <small className="narrow">{plural(tags.length, 'tag')}, {size}{newest && `, ${timeAgo(newest.created_at)}`}</small>
                      </div>
                    </div>
                  </td>
                  <td className="num wide">{tags.length.toLocaleString('en')}</td>
                  <td className="num wide">{size}</td>
                  <td className="wide" title={newest ? formatDate(newest.created_at) : undefined}>{newest ? timeAgo(newest.created_at) : 'Never'}</td>
                  {admin && (
                    <td className="actions">
                      <ActionMenu
                        label={`Actions for ${fullName}`}
                        items={[{
                          label: 'Delete repository',
                          icon: Trash2,
                          danger: true,
                          onSelect: async () => { if (await deleteRepository(fullName, tags.length)) onDeleted(); },
                        }]}
                      />
                    </td>
                  )}
                </tr>
              );
            })}
          </tbody>
        ))}
      </table>
    </div>
  );
}

export default RepositoryTable;
