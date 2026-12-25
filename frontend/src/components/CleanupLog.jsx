import { useLayoutEffect, useRef } from 'react';
import { Download } from 'lucide-react';
import { formatBytes } from '../utils/formatBytes';
import { Button } from './ui';

const WHAT = { tag: 'tag', manifest: 'manifest', layer: 'layer' };

function describe({ kind, name, bytes }, remove) {
  const size = bytes ? formatBytes(bytes) : '';
  if (WHAT[kind]) return { verb: `${remove ? 'Deleted' : 'Would delete'} ${WHAT[kind]}`, name, size };
  if (kind === 'clean') return { verb: 'Checked, nothing to delete' };
  if (kind === 'found') return { verb: `Not needed any more: ${name}`, size };
  if (kind === 'done') return { verb: `Finished, deleted ${name}`, size };
  return { verb: `Skipped: ${name}` };
}

const clock = (at) => new Date(at).toLocaleTimeString([], { hour12: false });

function CleanupLog({ lines, remove, startedAt }) {
  const box = useRef(null);
  const follow = useRef(true);

  // Follow new lines, unless the reader scrolled up.
  useLayoutEffect(() => {
    if (follow.current) box.current.scrollTop = box.current.scrollHeight;
  }, [lines]);

  const save = () => {
    const text = lines.map((l) => {
      const { verb, name = '', size = '' } = describe(l, remove);
      return [l.at, l.repository, verb, name, size].filter(Boolean).join('  ');
    }).join('\n');
    const link = document.createElement('a');
    link.href = URL.createObjectURL(new Blob([`${text}\n`], { type: 'text/plain' }));
    link.download = `refity-cleanup-${startedAt.slice(0, 19).replace(/[:T]/g, '-')}.log`;
    link.click();
    setTimeout(() => URL.revokeObjectURL(link.href), 1000);
  };

  return (
    <section className="log" aria-label="Log">
      <header>
        <h3>Log</h3>
        <Button size="small" icon={Download} onClick={save}>Download</Button>
      </header>
      <div
        ref={box}
        className="log-lines"
        tabIndex="0"
        role="group"
        aria-label="Log lines"
        onScroll={(e) => {
          const el = e.currentTarget;
          follow.current = el.scrollHeight - el.scrollTop - el.clientHeight < 24;
        }}
      >
        <ol>
          {lines.map((l) => {
            const { verb, name, size } = describe(l, remove);
            return (
              <li key={l.n} className={`log-${l.kind}`}>
                <time dateTime={l.at}>{clock(l.at)}</time>
                <b>{l.repository}</b>
                <span>{verb}{name && <code title={name}>{name.startsWith('sha256:') ? name.slice(0, 19) : name}</code>}</span>
                <small>{size}</small>
              </li>
            );
          })}
        </ol>
      </div>
    </section>
  );
}

export default CleanupLog;
