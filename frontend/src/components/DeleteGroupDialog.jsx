import { useEffect, useState } from 'react';
import { groupsAPI, repositoriesAPI } from '../services/api';
import { errorMessage, plural } from '../utils/image';
import { Button, Dialog, Notice } from './ui';
import { useFeedback } from './Feedback';
import { trashNote } from './RepositoryTable';

const fetchContent = async (group) => {
  const { repositories, own_tags: ownTags } = await groupsAPI.getRepositories(group);
  return { repositories: (repositories || []).map((r) => ({ name: r.name, tags: r.tags?.length ?? 0 })), ownTags: ownTags ?? 0 };
};

// Asks, then deletes the repositories one request at a time and the group last. onClose(changed) tells
// whether anything was deleted.
function DeleteGroupDialog({ group, onClose }) {
  const { toast } = useFeedback();
  const [content, setContent] = useState(null);
  const [typed, setTyped] = useState('');
  const [progress, setProgress] = useState(null); // {done, total, name} while deleting
  const [error, setError] = useState('');
  const [note, setNote] = useState('');
  const [changed, setChanged] = useState(false);

  useEffect(() => {
    // Asked again here: the page may have been open for a while.
    fetchContent(group).then(setContent, (e) => setError(errorMessage(e)));
    trashNote().then(setNote);
  }, [group]);

  const busy = progress !== null;
  useEffect(() => {
    if (!busy) return undefined;
    const warn = (e) => e.preventDefault();
    window.addEventListener('beforeunload', warn);
    return () => window.removeEventListener('beforeunload', warn);
  }, [busy]);

  const count = content?.repositories.length ?? 0;
  const isEmpty = content && count === 0 && content.ownTags === 0;
  const tagCount = content ? content.repositories.reduce((n, r) => n + r.tags, content.ownTags) : 0;
  const ready = content && !busy && (isEmpty || typed === group);

  const run = async () => {
    if (!ready) return;
    setError('');
    const failed = [];
    let deletedAny = changed;
    for (const [i, { name }] of content.repositories.entries()) {
      setProgress({ done: i, total: count, name });
      try {
        await repositoriesAPI.delete(`${group}/${name}`);
        deletedAny = true;
      } catch (e) {
        failed.push(`${name}: ${errorMessage(e)}`);
      }
    }
    try {
      // A proxy can give up on a request that the server still finishes, so look at what is really left.
      if (failed.length > 0 && (await fetchContent(group)).repositories.length > 0) {
        throw new Error(`${failed.length} of ${count} repositories could not be deleted. ${failed.slice(0, 3).join('; ')}`);
      }
      setProgress({ done: count, total: count, name: '' });
      await groupsAPI.delete(group);
      toast(`Deleted group ${group}.`);
      onClose(true);
    } catch (e) {
      setChanged(deletedAny);
      setError(errorMessage(e));
      await fetchContent(group).then(setContent, () => {}); // what is left, for another try
      setProgress(null);
    }
  };

  const close = () => { if (!busy) onClose(changed); };

  return (
    <Dialog
      title="Delete group"
      onClose={close}
      onSubmit={run}
      footer={(
        <>
          <Button onClick={close} disabled={busy}>Cancel</Button>
          <Button type="submit" variant="danger" busy={busy} disabled={!ready}>{busy ? 'Deleting' : 'Delete group'}</Button>
        </>
      )}
    >
      {error && <Notice>{error}</Notice>}
      {!content && !error && <p className="muted" role="status">Looking up what is in {group}…</p>}
      {isEmpty && <p>The group <strong>{group}</strong> is empty. Only its name and folder are removed.</p>}
      {content && !isEmpty && !busy && (
        <>
          <p>
            This deletes <strong>{group}</strong> with {plural(count, 'repository', 'repositories')} and {plural(tagCount, 'tag')}.
            Servers that still use one of these images can no longer pull it. {note.replace('restore it', 'restore the repositories')}
            {content.ownTags > 0 && ` The ${plural(content.ownTags, 'tag')} pushed without a group cannot be restored.`}
          </p>
          <ul className="tag-list">
            {content.repositories.map((r) => <li key={r.name}>{r.name} <span className="muted">{r.tags}</span></li>)}
            {content.ownTags > 0 && <li>{group} <span className="muted">{content.ownTags}, pushed without a group</span></li>}
          </ul>
          <label className="field">
            <span>Type <strong>{group}</strong> to confirm</span>
            <input className="input" value={typed} onChange={(e) => setTyped(e.target.value)} autoFocus autoComplete="off" spellCheck="false" />
          </label>
        </>
      )}
      {busy && (
        <div className="run-progress" role="status">
          <progress value={progress.done} max={progress.total + 1} aria-label="Progress" />
          <p>{progress.name ? <>Deleting <strong>{progress.name}</strong>, {progress.done + 1} of {progress.total}</> : 'Deleting the group'}</p>
          <p className="muted">Keep this page open.</p>
        </div>
      )}
    </Dialog>
  );
}

export default DeleteGroupDialog;
