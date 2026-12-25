import { useCallback, useEffect, useState } from 'react';
import { Link } from 'react-router-dom';
import { vulnerabilitiesAPI } from '../services/api';
import { formatDate, timeAgo } from '../utils/formatDate';
import { errorMessage, plural } from '../utils/image';
import { PAGE_SIZE, useListView } from '../hooks/useListView';
import { Button, Command, Dialog, Notice, Pager, SearchField, SkeletonRows, SortHeader } from '../components/ui';
import { repositoryLink } from '../components/RepositoryTable';
import { useFeedback } from '../components/Feedback';
import DigestMark from '../components/DigestMark';
import Severities from '../components/Severities';
import Shell from '../components/Shell';

const POLL_MS = 15000;
const SILENT_MS = 60 * 60 * 1000;

const COLUMNS = {
  name: (i) => `${i.repository}:${i.tags[0]}`,
  // Critical ones first, the others decide between equals.
  critical: (i) => (i.scanned_at ? 1 + i.critical * 1e12 + i.high * 1e8 + i.medium * 1e4 + i.low : 0),
  high: (i) => i.high,
  medium: (i) => i.medium,
  fixable: (i) => i.fixable,
  scanned: (i) => i.scanned_at ?? '',
};
const textOf = (i) => `${i.repository} ${i.tags.join(' ')}`;
const imageLink = (i) => `${repositoryLink(...i.repository.split('/'))}/image/${encodeURIComponent(i.tags[0])}`;

function Count({ value, scanned }) {
  if (!scanned) return <span className="zero">–</span>;
  return <span className={value ? undefined : 'zero'}>{value.toLocaleString('en')}</span>;
}

function Images({ images }) {
  const view = useListView(images, { columns: COLUMNS, textOf, defaultSort: 'critical' });
  return (
    <>
      <div className="toolbar"><SearchField label="Find an image" value={view.search} onChange={view.setSearch} /></div>
      {view.total === 0 && <p className="no-match">No image matches “{view.search}”.</p>}
      {view.total > 0 && (
        <div className="table-frame">
          <table className="table">
            <thead>
              <tr>
                <SortHeader view={view} column="name">Image</SortHeader>
                <SortHeader view={view} column="critical" className="num wide">Critical</SortHeader>
                <SortHeader view={view} column="high" className="num wide">High</SortHeader>
                <SortHeader view={view} column="medium" className="num wide">Medium</SortHeader>
                <SortHeader view={view} column="fixable" className="num wide">With a fix</SortHeader>
                <SortHeader view={view} column="scanned" className="wide">Checked</SortHeader>
              </tr>
            </thead>
            <tbody>
              {view.visible.map((i) => (
                <tr key={i.repository + i.digest} className="is-link">
                  <td>
                    <div className="identity">
                      <DigestMark digest={i.digest} />
                      <div>
                        <Link className="row-link" to={imageLink(i)}>{i.repository}:{i.tags[0]}</Link>
                        {i.error && <small className="is-error">Scan failed: {i.error}</small>}
                        <small className="narrow">{!i.scanned_at && 'Not scanned yet'}{i.scanned_at && (i.critical + i.high + i.medium + i.low > 0 ? <Severities counts={i} /> : 'None found')}</small>
                      </div>
                    </div>
                  </td>
                  <td className="num wide">{i.critical > 0 ? <span className="severity is-critical">{i.critical}</span> : <Count value={0} scanned={i.scanned_at} />}</td>
                  <td className="num wide"><Count value={i.high} scanned={i.scanned_at} /></td>
                  <td className="num wide"><Count value={i.medium} scanned={i.scanned_at} /></td>
                  <td className="num wide"><Count value={i.fixable} scanned={i.scanned_at} /></td>
                  <td className="wide" title={i.scanned_at ? formatDate(i.scanned_at) : undefined}>{i.scanned_at ? timeAgo(i.scanned_at) : 'Not yet'}</td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      )}
      <Pager label="Image pages" page={view.page} pageSize={PAGE_SIZE} total={view.total} onPage={view.setPage} />
    </>
  );
}

function Settings({ state, onSaved }) {
  const { toast } = useFeedback();
  const [enabled, setEnabled] = useState(state.enabled);
  const [newest, setNewest] = useState(String(state.newest));
  const [error, setError] = useState('');
  const [isSaving, setIsSaving] = useState(false);
  const isChanged = enabled !== state.enabled || Number(newest) !== state.newest;

  const save = async (e) => {
    e.preventDefault();
    setIsSaving(true);
    setError('');
    try {
      await vulnerabilitiesAPI.save({ enabled, newest: Number(newest) });
      toast(enabled ? 'Saved. The scanner starts within a minute.' : 'Images are only scanned when you ask for it.');
      await onSaved();
    } catch (err) {
      setError(errorMessage(err));
    } finally {
      setIsSaving(false);
    }
  };

  return (
    <form className="settings" onSubmit={save}>
      <h2>What is scanned</h2>
      <label className="checkbox"><input type="checkbox" checked={enabled} onChange={(e) => setEnabled(e.target.checked)} /><span>Scan new images, and check all again every day</span></label>
      {enabled && (
        <label className="field">
          <span>Newest images per repository</span>
          <input type="number" min="0" max="1000" required className="input input-short" value={newest} onChange={(e) => setNewest(e.target.value)} />
          <small>0 scans every image with a tag. Any single one can be scanned from its own page.</small>
        </label>
      )}
      {error && <small className="is-error" role="alert">{error}</small>}
      <div className="settings-foot">
        <Button type="submit" variant={isChanged ? 'primary' : 'quiet'} busy={isSaving} disabled={!isChanged}>Save</Button>
      </div>
    </form>
  );
}

function SetupDialog({ secret, onClose }) {
  return (
    <Dialog title="Start the scanner" onClose={onClose} onSubmit={onClose} footer={<Button type="submit" variant="primary">Done</Button>}>
      <Notice kind="warning">Copy the token now. It is not shown again.</Notice>
      <p>Add these two lines to the <code>.env</code> file of Refity:</p>
      <Command text={`SCANNER_TOKEN=${secret}`} />
      <Command text="COMPOSE_PROFILES=scanner" />
      <p>Then start it. It needs about 2 GB of disk space for the list of vulnerabilities, and 1.5 GB more once an image contains Java.</p>
      <Command text="docker compose up -d" />
    </Dialog>
  );
}

function Vulnerabilities() {
  const { confirm, toast } = useFeedback();
  const [state, setState] = useState(null);
  const [error, setError] = useState('');
  const [secret, setSecret] = useState('');
  const [isBusy, setIsBusy] = useState(false);

  const load = useCallback(() => vulnerabilitiesAPI.get()
    .then((r) => { setState(r); setError(''); })
    .catch((e) => setError(errorMessage(e))), []);
  useEffect(() => {
    load();
    const timer = setInterval(load, POLL_MS);
    return () => clearInterval(timer);
  }, [load]);

  const setUp = async () => {
    if (state.has_token && !(await confirm({
      title: 'Create a new token for the scanner?',
      body: <p>The token it uses now stops working at once.</p>,
      confirmLabel: 'Create token',
    }))) return;
    setIsBusy(true);
    try {
      setSecret((await vulnerabilitiesAPI.createToken()).secret);
      await load();
    } catch (e) {
      toast(errorMessage(e), { error: true });
    }
    setIsBusy(false);
  };

  const seen = state?.scanner_seen_at;
  const isSilent = state?.has_token && (!seen || Date.now() - new Date(seen) > SILENT_MS);
  const scanned = state?.images.filter((i) => i.scanned_at) || [];
  const affected = scanned.filter((i) => i.critical > 0).length;

  return (
    <Shell
      title="Vulnerabilities"
      summary="Known security problems in the packages inside your images."
      actions={state?.has_token && <Button busy={isBusy} onClick={setUp}>New scanner token</Button>}
    >
      {error && <Notice action={<Button size="small" onClick={load}>Try again</Button>}>The results could not be loaded: {error}</Notice>}
      {!state && !error && <SkeletonRows />}
      {state && !state.has_token && (
        <div className="run-empty">
          <h2>No scanner yet</h2>
          <p>The scanner is a small container of its own. It downloads each image once, lists what is inside, and compares that every day with the newest known vulnerabilities, one image at a time.</p>
          <Button variant="primary" busy={isBusy} onClick={setUp}>Set up the scanner</Button>
        </div>
      )}
      {state?.has_token && (
        <div className="cleanup">
          <div className="stack">
            {isSilent && <Notice kind="warning">{seen ? `The scanner was last heard from ${timeAgo(seen)}. Check that its container is running.` : 'The scanner has not reported since Refity started. It asks for work every minute.'}</Notice>}
            <dl className="facts-row">
              <div><dt>Scanned</dt><dd>{scanned.length} of {plural(state.images.length, 'image')}</dd></div>
              <div><dt>With critical ones</dt><dd>{plural(affected, 'image')}</dd></div>
              <div><dt>Scanner</dt><dd title={formatDate(seen)}>{seen ? `Seen ${timeAgo(seen)}` : 'Not seen yet'}</dd></div>
            </dl>
            {state.images.length > 0 && <Images images={state.images} />}
          </div>
          <aside><Settings key={`${state.enabled} ${state.newest}`} state={state} onSaved={load} /></aside>
        </div>
      )}
      {secret && <SetupDialog secret={secret} onClose={() => setSecret('')} />}
    </Shell>
  );
}

export default Vulnerabilities;
