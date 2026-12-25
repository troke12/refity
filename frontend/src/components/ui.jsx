import { useEffect, useRef, useState } from 'react';
import { ArrowDown, ArrowUp, Check, CircleAlert, CircleCheck, Copy, Eye, EyeOff, LoaderCircle, MoreHorizontal, Search, TriangleAlert, X } from 'lucide-react';

export function Button({ variant = 'quiet', size, busy, icon: Icon, children, className = '', disabled, ...rest }) {
  return (
    <button
      type="button"
      className={`btn btn-${variant} ${size === 'small' ? 'btn-small' : ''} ${className}`}
      disabled={disabled || busy}
      aria-busy={busy || undefined}
      {...rest}
    >
      {busy ? <LoaderCircle className="spin" aria-hidden="true" /> : Icon && <Icon aria-hidden="true" />}
      {children}
    </button>
  );
}

export function IconButton({ label, icon: Icon, busy, className = '', ...rest }) {
  return (
    <button type="button" className={`icon-btn ${className}`} aria-label={label} title={label} disabled={busy} {...rest}>
      {busy ? <LoaderCircle className="spin" aria-hidden="true" /> : <Icon aria-hidden="true" />}
    </button>
  );
}

function useCopy() {
  const [copied, setCopied] = useState(false);
  const timer = useRef();
  useEffect(() => () => clearTimeout(timer.current), []);
  const copy = async (text) => {
    try {
      await navigator.clipboard.writeText(text);
    } catch {
      return; // no clipboard on plain http: the text can still be selected
    }
    setCopied(true);
    clearTimeout(timer.current);
    timer.current = setTimeout(() => setCopied(false), 1800);
  };
  return [copied, copy];
}

export function CopyButton({ text, label }) {
  const [copied, copy] = useCopy();
  return <IconButton label={copied ? 'Copied' : label} icon={copied ? Check : Copy} className={copied ? 'is-done' : ''} onClick={() => copy(text)} />;
}

export function Command({ text }) {
  return (
    <div className="command">
      <code>{text}</code>
      <CopyButton text={text} label="Copy command" />
    </div>
  );
}

const NOTICE_ICONS = { error: CircleAlert, warning: TriangleAlert, success: CircleCheck };

export function Notice({ kind = 'error', children, action }) {
  const Icon = NOTICE_ICONS[kind];
  return (
    <div className={`notice notice-${kind}`} role={kind === 'error' ? 'alert' : 'status'}>
      <Icon aria-hidden="true" />
      <div>{children}</div>
      {action}
    </div>
  );
}

export function PasswordInput({ visible, onToggle, ...rest }) {
  return (
    <div className="input-with-button">
      <input type={visible ? 'text' : 'password'} className="input" {...rest} />
      {onToggle && <IconButton label={visible ? 'Hide password' : 'Show password'} icon={visible ? EyeOff : Eye} onClick={onToggle} />}
    </div>
  );
}

export function Dialog({ title, onClose, children, footer, onSubmit }) {
  const ref = useRef(null);
  useEffect(() => {
    const dialog = ref.current;
    dialog.showModal();
    // React handles autoFocus before the dialog is open, so the browser would focus the close button.
    dialog.querySelector('[data-autofocus]')?.focus();
    return () => dialog.close();
  }, []);
  return (
    <dialog
      ref={ref}
      className="dialog"
      aria-labelledby="dialog-title"
      onCancel={(e) => { e.preventDefault(); onClose(); }}
      onMouseDown={(e) => { if (e.target === ref.current) onClose(); }}
    >
      <form onSubmit={(e) => { e.preventDefault(); onSubmit(); }}>
        <header>
          <h2 id="dialog-title">{title}</h2>
          <IconButton label="Close" icon={X} onClick={onClose} />
        </header>
        <div className="dialog-body">{children}</div>
        <footer>{footer}</footer>
      </form>
    </dialog>
  );
}

// Uses the popover API: it sits above everything and closes on Escape or a click outside by itself.
export function ActionMenu({ label, items, disabled }) {
  const button = useRef(null);
  const menu = useRef(null);

  const open = () => {
    const box = button.current.getBoundingClientRect();
    const el = menu.current;
    el.showPopover();
    const below = box.bottom + 4;
    const top = below + el.offsetHeight > window.innerHeight - 8 ? box.top - el.offsetHeight - 4 : below;
    el.style.top = `${top}px`;
    el.style.left = `${Math.max(8, box.right - el.offsetWidth)}px`;
    window.addEventListener('scroll', () => el.matches(':popover-open') && el.hidePopover(), { once: true, passive: true });
  };

  return (
    <>
      <button ref={button} type="button" className="icon-btn" aria-label={label} title={label} aria-haspopup="true" disabled={disabled} onClick={open}>
        <MoreHorizontal aria-hidden="true" />
      </button>
      <div ref={menu} popover="auto" className="menu">
        {items.map(({ label: text, hint, icon: Icon, danger, onSelect }) => (
          <button
            key={text}
            type="button"
            className={danger ? 'is-danger' : undefined}
            onClick={() => { menu.current.hidePopover(); onSelect(); }}
          >
            <Icon aria-hidden="true" />
            <span>{text}{hint && <small>{hint}</small>}</span>
          </button>
        ))}
      </div>
    </>
  );
}

export function SearchField({ label, value, onChange }) {
  return (
    <label className="search">
      <Search aria-hidden="true" />
      <input type="search" placeholder={label} aria-label={label} value={value} onChange={(e) => onChange(e.target.value)} />
    </label>
  );
}

// A column header that sorts its table. view comes from useListView.
export function SortHeader({ view, column, children, className = '', title }) {
  const active = view.sort === column;
  const Icon = view.descending ? ArrowDown : ArrowUp;
  return (
    <th className={className} title={title} aria-sort={active ? (view.descending ? 'descending' : 'ascending') : undefined}>
      <button type="button" className={`sort ${active ? 'is-active' : ''}`} onClick={() => view.sortBy(column)}>
        {children}<Icon aria-hidden="true" />
      </button>
    </th>
  );
}

export function Pager({ label, page, pageSize, total, onPage }) {
  const last = Math.max(0, Math.ceil(total / pageSize) - 1);
  if (last === 0) return null;
  return (
    <nav className="pager" aria-label={label}>
      <span className="muted">{page * pageSize + 1}–{Math.min(total, (page + 1) * pageSize)} of {total}</span>
      <Button size="small" disabled={page === 0} onClick={() => onPage(page - 1)}>Previous</Button>
      <Button size="small" disabled={page === last} onClick={() => onPage(page + 1)}>Next</Button>
    </nav>
  );
}

export function SkeletonRows({ rows = 6 }) {
  return (
    <div className="skeleton" role="status" aria-label="Loading">
      {Array.from({ length: rows }, (_, i) => <div key={i} style={{ '--w': `${34 + ((i * 17) % 30)}%` }} />)}
    </div>
  );
}
