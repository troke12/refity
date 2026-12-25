import { useState } from 'react';
import { maintenanceAPI } from '../services/api';
import { errorMessage } from '../utils/image';
import { Button } from './ui';
import { useFeedback } from './Feedback';

const toText = (list) => list.join(', ');
const toList = (text) => text.split(/[\s,]+/).filter(Boolean);

const FIELDS = [
  { key: 'protected_tags', label: 'Never clean up these tags', placeholder: 'latest, prod-*' },
  { key: 'excluded_repositories', label: 'Skip these repositories', placeholder: 'mygroup/myapp, base/*' },
  { key: 'immutable_tags', label: 'Immutable tags', placeholder: 'v*.*.*', help: 'Cannot be overwritten or deleted, not even by a cleanup.' },
];

const textsOf = (policy) => Object.fromEntries(FIELDS.map((f) => [f.key, toText(policy[f.key])]));

// The parent holds the saved rules, so it can tell whether a preview is still valid.
function TagRules({ policy, onSaved, disabled }) {
  const { toast } = useFeedback();
  const [keepLast, setKeepLast] = useState(String(policy.keep_last));
  const [pulledDays, setPulledDays] = useState(String(policy.keep_pulled_days));
  const [texts, setTexts] = useState(() => textsOf(policy));
  const [error, setError] = useState('');
  const [isSaving, setIsSaving] = useState(false);

  const saved = textsOf(policy);
  const isChanged = keepLast !== String(policy.keep_last) || pulledDays !== String(policy.keep_pulled_days) || FIELDS.some((f) => texts[f.key] !== saved[f.key]);

  const save = async (e) => {
    e.preventDefault();
    setIsSaving(true);
    setError('');
    try {
      const next = await maintenanceAPI.saveTagPolicy({
        keep_last: Number(keepLast),
        keep_pulled_days: Number(pulledDays),
        ...Object.fromEntries(FIELDS.map((f) => [f.key, toList(texts[f.key])])),
      });
      setKeepLast(String(next.keep_last));
      setPulledDays(String(next.keep_pulled_days));
      setTexts(textsOf(next));
      onSaved(next);
      toast('Rules saved.');
    } catch (err) {
      setError(errorMessage(err));
    } finally {
      setIsSaving(false);
    }
  };

  return (
    <form onSubmit={save} className="settings">
      <h2>Rules</h2>
      <p>Every cleanup follows these. Separate patterns with commas; * matches anything.</p>
      <label className="field">
        <span>Images to keep per repository</span>
        <input className="input input-short" type="number" min="0" max="10000" required value={keepLast} onChange={(e) => setKeepLast(e.target.value)} />
        <small>{Number(keepLast) > 0 ? 'Older images are deleted with their tags.' : '0 keeps every image that has a tag.'}</small>
      </label>
      <label className="field">
        <span>Keep images pulled within this many days</span>
        <input className="input input-short" type="number" min="0" max="3650" required value={pulledDays} onChange={(e) => setPulledDays(e.target.value)} />
        <small>{Number(pulledDays) > 0 ? 'They stay even when they are older. Pulls are counted since version 1.5.0.' : '0 ignores when an image was last pulled.'}</small>
      </label>
      {FIELDS.map((f) => (
        <label className="field" key={f.key}>
          <span>{f.label}</span>
          <input className="input" placeholder={f.placeholder} value={texts[f.key]} onChange={(e) => setTexts({ ...texts, [f.key]: e.target.value })} autoComplete="off" spellCheck="false" />
          {f.help && <small>{f.help}</small>}
        </label>
      ))}
      {error && <small className="is-error" role="alert">{error}</small>}
      <Button type="submit" variant={isChanged ? 'primary' : 'quiet'} busy={isSaving} disabled={disabled || !isChanged}>Save rules</Button>
    </form>
  );
}

export default TagRules;
