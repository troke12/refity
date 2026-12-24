import { useState } from 'react';
import { maintenanceAPI } from '../services/api';

const toText = (list) => list.join(', ');
const toList = (text) => text.split(/[\s,]+/).filter(Boolean);

const FIELDS = [
  { key: 'protected_tags', label: 'Never clean up these tags', placeholder: 'latest, prod-*' },
  { key: 'excluded_repositories', label: 'Skip these repositories', placeholder: 'mygroup/myapp, base/*' },
  { key: 'immutable_tags', label: 'Immutable tags', placeholder: 'v*.*.*', help: 'Cannot be overwritten or deleted, also not by a cleanup.' },
];

// Rules that every cleanup follows. The parent holds the saved rules, so it can tell whether a preview is still valid.
function TagRules({ policy, onSaved, disabled }) {
  const [keepLast, setKeepLast] = useState(String(policy.keep_last));
  const [texts, setTexts] = useState(() => Object.fromEntries(FIELDS.map((f) => [f.key, toText(policy[f.key])])));
  const [message, setMessage] = useState(null);
  const [isSaving, setIsSaving] = useState(false);

  const save = async (e) => {
    e.preventDefault();
    setIsSaving(true);
    setMessage(null);
    try {
      const saved = await maintenanceAPI.saveTagPolicy({
        keep_last: Number(keepLast),
        ...Object.fromEntries(FIELDS.map((f) => [f.key, toList(texts[f.key])])),
      });
      setKeepLast(String(saved.keep_last));
      setTexts(Object.fromEntries(FIELDS.map((f) => [f.key, toText(saved[f.key])])));
      onSaved(saved);
      setMessage({ text: 'Rules saved.' });
    } catch (err) {
      setMessage({ error: true, text: err.response?.data?.errors?.[0]?.message || err.message });
    } finally {
      setIsSaving(false);
    }
  };

  return (
    <form onSubmit={save} className="border-bottom mb-4 pb-4">
      <h6>Tag rules</h6>
      <p className="text-muted small">
        Separate patterns with commas; * matches anything. Images pushed within the last 24 hours always stay.
      </p>
      <div className="row g-3">
        <div className="col-md-6">
          <label htmlFor="rule-keep" className="form-label small mb-1">Images to keep per repository</label>
          <input
            id="rule-keep"
            type="number"
            min="0"
            max="10000"
            required
            className="form-control"
            value={keepLast}
            onChange={(e) => setKeepLast(e.target.value)}
            aria-describedby="rule-keep-help"
          />
          <div id="rule-keep-help" className="form-text">
            {Number(keepLast) > 0
              ? 'A cleanup deletes older images together with their tags.'
              : '0 keeps every image that has a tag.'}
          </div>
        </div>
        {FIELDS.map((f) => (
          <div className="col-md-6" key={f.key}>
            <label htmlFor={`rule-${f.key}`} className="form-label small mb-1">{f.label}</label>
            <input
              id={`rule-${f.key}`}
              type="text"
              className="form-control"
              placeholder={f.placeholder}
              value={texts[f.key]}
              onChange={(e) => setTexts({ ...texts, [f.key]: e.target.value })}
            />
            {f.help && <div className="form-text">{f.help}</div>}
          </div>
        ))}
      </div>
      <div className="d-flex align-items-center gap-3 mt-3">
        <button type="submit" className="btn btn-primary" disabled={disabled || isSaving}>Save rules</button>
        <span aria-live="polite" className={`small ${message?.error ? 'text-danger' : 'text-success'}`}>{message?.text}</span>
      </div>
    </form>
  );
}

export default TagRules;
