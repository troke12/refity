import { useState } from 'react';
import { groupsAPI } from '../services/api';
import { errorMessage } from '../utils/image';
import { Button, Dialog } from './ui';

function problemWith(name) {
  if (name.length < 2) return 'Use at least 2 characters.';
  if (name.length > 255) return 'Use at most 255 characters.';
  if (!/^[a-z0-9._-]+$/.test(name)) return 'Use only lowercase letters, numbers, dots, hyphens and underscores.';
  if (/[._-]{2,}/.test(name)) return 'Dots, hyphens and underscores cannot follow each other.';
  if (/^[._-]|[._-]$/.test(name)) return 'Start and end with a letter or number.';
  return '';
}

function CreateGroupDialog({ onClose, onCreated }) {
  const [name, setName] = useState('');
  const [error, setError] = useState('');
  const [isCreating, setIsCreating] = useState(false);

  const submit = async () => {
    const trimmed = name.trim();
    const problem = problemWith(trimmed);
    if (problem) {
      setError(problem);
      return;
    }
    setIsCreating(true);
    try {
      await groupsAPI.create(trimmed);
      onCreated(trimmed);
    } catch (err) {
      setError(errorMessage(err));
      setIsCreating(false);
    }
  };

  return (
    <Dialog
      title="New group"
      onClose={onClose}
      onSubmit={submit}
      footer={(
        <>
          <Button onClick={onClose}>Cancel</Button>
          <Button type="submit" variant="primary" busy={isCreating} disabled={!name.trim()}>Create group</Button>
        </>
      )}
    >
      <label className="field">
        <span>Name</span>
        <input
          className="input"
          value={name}
          onChange={(e) => { setName(e.target.value); setError(''); }}
          placeholder="backend"
          aria-invalid={Boolean(error)}
          aria-describedby="group-help"
          disabled={isCreating}
          data-autofocus
          autoComplete="off"
          spellCheck="false"
        />
        <small id="group-help" className={error ? 'is-error' : undefined}>
          {error || 'The first part of every image name in it, such as backend/api. Pushing to a new group also creates it.'}
        </small>
      </label>
    </Dialog>
  );
}

export default CreateGroupDialog;
