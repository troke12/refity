import { useCallback, useEffect, useState } from 'react';
import { Folder, Trash2 } from 'lucide-react';
import { trashAPI } from '../services/api';
import { formatBytes } from '../utils/formatBytes';
import { formatDate, timeAgo } from '../utils/formatDate';
import { errorMessage, plural } from '../utils/image';
import { ActionMenu, Button, Notice, Pager, SearchField, SkeletonRows } from '../components/ui';
import { useFeedback } from '../components/Feedback';
import DigestMark from '../components/DigestMark';
import Shell from '../components/Shell';

const PAGE_SIZE = 20;

const nameOf = (item) => {
  if (item.kind === 'repository') return item.repository;
  if (item.tags.length > 0) return `${item.repository}:${item.tags[0]}`;
  return `${item.repository}@${item.digest.slice(7, 19)}`;
};
const contentOf = (item) => {
  if (item.kind === 'repository') return `Repository with ${plural(item.tags.length, 'tag')}`;
  if (item.kind === 'tag') return 'Tag';
  return item.tags.length > 1 ? `Image with ${item.tags.length} tags` : 'Image';
};

function Trash() {
  const { confirm, toast } = useFeedback();
  const [trash, setTrash] = useState(null);
  const [days, setDays] = useState('');
  const [error, setError] = useState('');
  const [busy, setBusy] = useState(null);
  const [isSaving, setIsSaving] = useState(false);
  const [search, setSearch] = useState('');
  const [page, setPage] = useState(0);

  const load = useCallback(() => trashAPI.list()
    .then((r) => { setTrash(r); setError(''); return r; })
    .catch((e) => setError(errorMessage(e))), []);
  useEffect(() => { load().then((r) => r && setDays(String(r.days))); }, [load]);

  const isLeaving = (item) => new Date(item.expires_at) <= new Date();
  const leaving = trash?.items.some(isLeaving);
  useEffect(() => {
    if (!leaving) return undefined;
    const timer = setInterval(load, 3000);
    return () => clearInterval(timer);
  }, [leaving, load]);

  const restore = async (item) => {
    setBusy(item.id);
    try {
      const { skipped_tags: skipped } = await trashAPI.restore(item.id);
      toast(skipped.length > 0
        ? `Restored ${nameOf(item)}. Not these tags, which exist again: ${skipped.join(', ')}.`
        : `Restored ${nameOf(item)}.`);
    } catch (e) {
      toast(`${nameOf(item)} was not restored: ${errorMessage(e)}`, { error: true });
    }
    await load();
    setBusy(null);
  };

  const remove = async (item) => {
    const yes = await confirm({
      title: item ? 'Delete for good' : 'Empty the trash',
      body: <p>{item ? <><strong>{nameOf(item)}</strong> cannot be restored after this.</> : `None of the ${plural(trash.items.length, 'item')} can be restored after this.`} Layers of tags and images are freed by the next cleanup.</p>,
      confirmLabel: item ? 'Delete for good' : 'Empty the trash',
    });
    if (!yes) return;
    try {
      await (item ? trashAPI.delete(item.id) : trashAPI.empty());
    } catch (e) {
      toast(errorMessage(e), { error: true });
    }
    load();
  };

  const save = async (e) => {
    e.preventDefault();
    setIsSaving(true);
    try {
      await trashAPI.setDays(Number(days));
      toast(Number(days) > 0 ? 'Saved. It applies to what is deleted from now on.' : 'The trash is off. Deleting is final from now on.');
      await load();
    } catch (err) {
      toast(errorMessage(err), { error: true });
    }
    setIsSaving(false);
  };

  const query = search.trim().toLowerCase();
  const matching = (trash?.items || []).filter((i) => !query || `${nameOf(i)} ${i.tags.join(' ')} ${i.deleted_by}`.toLowerCase().includes(query));
  const current = Math.min(page, Math.max(0, Math.ceil(matching.length / PAGE_SIZE) - 1));
  const visible = matching.slice(current * PAGE_SIZE, (current + 1) * PAGE_SIZE);
  const isChanged = trash && days !== String(trash.days);

  return (
    <Shell
      title="Trash"
      summary="Deleted tags, images and repositories. They cannot be pulled, but you can bring them back."
      actions={trash?.items.length > 0 && <Button variant="delete" icon={Trash2} onClick={() => remove(null)}>Empty trash</Button>}
    >
      {error && <Notice action={<Button size="small" onClick={load}>Try again</Button>}>The trash could not be loaded: {error}</Notice>}
      {!trash && !error && <SkeletonRows />}
      {trash && (
        <div className="cleanup">
          <div className="stack">
            {trash.items.length === 0 && (
              <div className="empty">
                <h2>The trash is empty</h2>
                <p>{trash.days > 0
                  ? `What you delete in the registry stays here for ${plural(trash.days, 'day')}. Images that a cleanup removes do not come here, because a cleanup is meant to free space at once.`
                  : 'The trash is off: what you delete is gone at once. Set a number of days to switch it on.'}
                </p>
              </div>
            )}
            {trash.items.length > PAGE_SIZE / 2 && <div className="toolbar"><SearchField label="Find in the trash" value={search} onChange={(v) => { setSearch(v); setPage(0); }} /></div>}
            {trash.items.length > 0 && matching.length === 0 && <p className="no-match">Nothing in the trash matches “{search}”.</p>}
            {visible.length > 0 && (
              <div className="table-frame">
                <table className="table">
                  <thead><tr><th>Deleted</th><th className="wide">By</th><th className="wide">Gone for good</th><th><span className="sr-only">Actions</span></th></tr></thead>
                  <tbody>
                    {visible.map((item) => (
                      <tr key={item.id}>
                        <td>
                          <div className="identity">
                            {item.kind === 'repository' ? <span className="identity-icon"><Folder aria-hidden="true" className="group-icon" /></span> : <DigestMark digest={item.digest} />}
                            <div>
                              <span className="tag-name" title={item.tags.join(', ')}>{nameOf(item)}</span>
                              <small className="cell-note">{contentOf(item)}{item.size > 0 && `, ${formatBytes(item.size)}`}</small>
                              <small className="narrow">{isLeaving(item) ? 'Being deleted' : `Gone ${timeAgo(item.expires_at)}`}</small>
                            </div>
                          </div>
                        </td>
                        <td className="wide">{item.deleted_by}<small className="cell-note" title={formatDate(item.deleted_at)}>{timeAgo(item.deleted_at)}</small></td>
                        <td className="wide" title={formatDate(item.expires_at)}>{isLeaving(item) ? <span className="muted">Being deleted</span> : timeAgo(item.expires_at)}</td>
                        <td className="actions">
                          <Button size="small" busy={busy === item.id} disabled={busy !== null || isLeaving(item)} onClick={() => restore(item)} aria-label={`Restore ${nameOf(item)}`}>Restore</Button>
                          <ActionMenu label={`Actions for ${nameOf(item)}`} disabled={isLeaving(item)} items={[{ label: 'Delete for good', icon: Trash2, danger: true, onSelect: () => remove(item) }]} />
                        </td>
                      </tr>
                    ))}
                  </tbody>
                </table>
              </div>
            )}
            <Pager label="Trash pages" page={current} pageSize={PAGE_SIZE} total={matching.length} onPage={setPage} />
          </div>
          <aside>
            <form className="settings" onSubmit={save}>
              <h2>How long</h2>
              <p>Until then a deleted image still takes up its space.</p>
              <label className="field">
                <span>Days to keep deleted things</span>
                <input className="input input-short" type="number" min="0" max="365" required value={days} onChange={(e) => setDays(e.target.value)} />
                <small>{Number(days) > 0 ? 'Applies to what is deleted from now on.' : '0 switches the trash off.'}</small>
              </label>
              <Button type="submit" variant={isChanged ? 'primary' : 'quiet'} busy={isSaving} disabled={!isChanged || days === ''}>Save</Button>
            </form>
          </aside>
        </div>
      )}
    </Shell>
  );
}

export default Trash;
