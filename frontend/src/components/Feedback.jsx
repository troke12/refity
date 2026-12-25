import { createContext, useCallback, useContext, useMemo, useState } from 'react';
import { CircleAlert, CircleCheck, X } from 'lucide-react';
import { Button, Dialog, IconButton } from './ui';

const FeedbackContext = createContext(null);

// useFeedback returns toast(text, {error}) and confirm({...}), which resolves to true or false.
export const useFeedback = () => useContext(FeedbackContext);

function ConfirmDialog({ title, children, confirmLabel, typeToConfirm, danger = true, onDone }) {
  const [typed, setTyped] = useState('');
  const ready = !typeToConfirm || typed === typeToConfirm;
  return (
    <Dialog
      title={title}
      onClose={() => onDone(false)}
      onSubmit={() => ready && onDone(true)}
      footer={(
        <>
          <Button onClick={() => onDone(false)} data-autofocus={typeToConfirm ? undefined : true}>Cancel</Button>
          <Button type="submit" variant={danger ? 'danger' : 'primary'} disabled={!ready}>{confirmLabel}</Button>
        </>
      )}
    >
      {children}
      {typeToConfirm && (
        <label className="field">
          <span>Type <strong>{typeToConfirm}</strong> to confirm</span>
          <input className="input" value={typed} onChange={(e) => setTyped(e.target.value)} data-autofocus autoComplete="off" spellCheck="false" />
        </label>
      )}
    </Dialog>
  );
}

export function FeedbackProvider({ children }) {
  const [toasts, setToasts] = useState([]);
  const [question, setQuestion] = useState(null);

  const dismiss = useCallback((id) => setToasts((list) => list.filter((t) => t.id !== id)), []);
  const toast = useCallback((text, { error = false } = {}) => {
    const id = crypto.getRandomValues(new Uint32Array(1))[0];
    setToasts((list) => [...list.slice(-2), { id, text, error }]);
    if (!error) setTimeout(() => dismiss(id), 5000); // errors stay until they are read
  }, [dismiss]);
  const confirm = useCallback((options) => new Promise((resolve) => {
    setQuestion({ ...options, onDone: (answer) => { setQuestion(null); resolve(answer); } });
  }), []);
  const value = useMemo(() => ({ toast, confirm }), [toast, confirm]);

  return (
    <FeedbackContext.Provider value={value}>
      {children}
      {question && <ConfirmDialog {...question}>{question.body}</ConfirmDialog>}
      <div className="toasts" role="status" aria-live="polite">
        {toasts.map((t) => (
          <div key={t.id} className={`toast ${t.error ? 'is-error' : ''}`}>
            {t.error ? <CircleAlert aria-hidden="true" /> : <CircleCheck aria-hidden="true" />}
            <span>{t.text}</span>
            <IconButton label="Dismiss" icon={X} onClick={() => dismiss(t.id)} />
          </div>
        ))}
      </div>
    </FeedbackContext.Provider>
  );
}
