import { useState } from 'react';
import { repositoriesAPI } from '../services/api';
import { errorMessage } from '../utils/image';
import { timeAgo } from '../utils/formatDate';
import { Button, Dialog } from './ui';
import { useFeedback } from './Feedback';

const TAG = /^[a-zA-Z0-9_][a-zA-Z0-9._-]{0,127}$/;

// Makes a tag point at the image of source ({name, digest}). onClose(true) after a change.
function MoveTagDialog({ repository, source, tags, onClose }) {
  const { toast } = useFeedback();
  const [name, setName] = useState('');
  const [error, setError] = useState('');
  const [isSaving, setIsSaving] = useState(false);

  const target = name.trim();
  const existing = tags.find((t) => t.name === target);
  const label = source.name || source.digest.slice(7, 19);
  const isSame = existing?.digest === source.digest;

  const help = () => {
    if (!target) return 'An existing tag, such as prod, or a new one.';
    if (!TAG.test(target)) return 'Use letters, digits, dots, hyphens and underscores.';
    if (isSame) return `${target} already points at this image.`;
    if (existing) return `${target} exists, pushed ${timeAgo(existing.created_at)}. It moves to ${label}, and the image it has now stays in the repository.`;
    return `${target} is a new tag.`;
  };

  const save = async () => {
    setIsSaving(true);
    setError('');
    try {
      // By digest: the tag may have been pushed again since the page was loaded.
      await repositoriesAPI.moveTag(repository, target, source.digest);
      toast(`${target} now points at ${label}.`);
      onClose(true);
    } catch (e) {
      setError(errorMessage(e));
      setIsSaving(false);
    }
  };

  const ready = TAG.test(target) && !isSame;
  return (
    <Dialog
      title={`Point a tag at ${label}`}
      onClose={() => onClose(false)}
      onSubmit={() => ready && save()}
      footer={(
        <>
          <Button onClick={() => onClose(false)}>Cancel</Button>
          <Button type="submit" variant="primary" busy={isSaving} disabled={!ready}>{existing ? 'Move tag' : 'Add tag'}</Button>
        </>
      )}
    >
      <label className="field">
        <span>Tag</span>
        <input className="input" list="known-tags" value={name} onChange={(e) => { setName(e.target.value); setError(''); }} placeholder="prod" data-autofocus autoComplete="off" spellCheck="false" aria-describedby="move-help" />
        <small id="move-help" className={error ? 'is-error' : undefined} role={error ? 'alert' : undefined}>{error || help()}</small>
      </label>
      <datalist id="known-tags">{tags.slice(0, 200).map((t) => <option key={t.name} value={t.name} />)}</datalist>
      <p className="muted">Nothing is pulled or pushed. Servers get the new image the next time they pull this tag.</p>
    </Dialog>
  );
}

export default MoveTagDialog;
