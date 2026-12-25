import { useEffect, useState } from 'react';
import { isAdmin, vulnerabilitiesAPI } from '../services/api';
import { formatDate, timeAgo } from '../utils/formatDate';
import { errorMessage, plural } from '../utils/image';
import { platformName } from '../utils/inspect';
import { Button, Notice } from './ui';
import { useFeedback } from './Feedback';
import Severities from './Severities';

const FIRST = 10;
const POLL_MS = 5000;

const linkOf = (id) => {
  if (id.startsWith('CVE-')) return `https://nvd.nist.gov/vuln/detail/${id}`;
  if (id.startsWith('GHSA-')) return `https://github.com/advisories/${id}`;
  return `https://osv.dev/vulnerability/${id}`;
};

function Finding({ finding: f }) {
  return (
    <li>
      <span className={`severity is-${f.severity.toLowerCase()}`}>{f.severity[0] + f.severity.slice(1).toLowerCase()}</span>
      <div>
        <p><strong>{f.package}</strong> {f.installed}{f.fixed ? <>, fixed in <strong>{f.fixed}</strong></> : ', no fix yet'}</p>
        <small><a href={linkOf(f.id)} target="_blank" rel="noreferrer">{f.id}</a>{f.title && ` ${f.title}`}</small>
        {f.where && <small>In {f.where}</small>}
      </div>
    </li>
  );
}

function ImageVulnerabilities({ image, platform, repository, onReload }) {
  const { toast } = useFeedback();
  const [onlyFixable, setOnlyFixable] = useState(false);
  const [showAll, setShowAll] = useState(false);
  const [waiting, setWaiting] = useState(false);
  const { scan } = platform;
  const scanned = image.platforms.find((p) => p.scan);
  const stamp = `${scan?.scanned_at} ${scan?.error}`;

  useEffect(() => setWaiting(false), [stamp]);
  useEffect(() => {
    if (!waiting) return undefined;
    const timer = setInterval(onReload, POLL_MS);
    return () => clearInterval(timer);
  }, [waiting, onReload]);

  if (!scan && !image.scanner) return null;
  const request = async () => {
    try {
      await vulnerabilitiesAPI.scan(repository, image.digest);
      setWaiting(true);
    } catch (e) {
      toast(errorMessage(e), { error: true });
    }
  };
  const list = (scan?.findings || []).filter((f) => !onlyFixable || f.fixed);
  const total = scan ? scan.critical + scan.high + scan.medium + scan.low : 0;
  const isOther = !scan && scanned;

  return (
    <section className="block">
      <div className="block-head">
        <h2>Known vulnerabilities</h2>
        {isAdmin() && image.scanner && !isOther && <Button size="small" busy={waiting} onClick={request}>{scan ? 'Scan again' : 'Scan now'}</Button>}
      </div>
      {waiting && <p className="muted" role="status">Next in line. The scanner starts within a minute.</p>}
      {isOther && <p className="muted">One platform per image is scanned, here {platformName(scanned)}.</p>}
      {!scan && !isOther && !waiting && <p className="muted">This image was not scanned yet.</p>}
      {scan?.error && <Notice kind="warning">The last scan failed: {scan.error}</Notice>}
      {scan?.scanned_at && (
        <>
          <p className="muted">
            {total === 0 ? 'None found' : `${scan.fixable.toLocaleString('en')} of ${total.toLocaleString('en')} have a fix`}, checked <span title={formatDate(scan.scanned_at)}>{timeAgo(scan.scanned_at)}</span>
          </p>
          {scan.end_of_life && <Notice kind="warning">{scan.system} gets no more security updates. Newer vulnerabilities may be missing here, so move to a newer version.</Notice>}
          {!scan.system && total === 0 && <p className="muted">The image contains no Linux distribution that the scanner knows, so there may have been little to check.</p>}
          {total > 0 && (
            <>
              <div className="block-head">
                <Severities counts={scan} />
                <label className="checkbox"><input type="checkbox" checked={onlyFixable} onChange={(e) => setOnlyFixable(e.target.checked)} /><span>Only with a fix</span></label>
              </div>
              {list.length > 0 && <ul className="findings">{(showAll ? list : list.slice(0, FIRST)).map((f, i) => <Finding key={`${i}-${f.id}`} finding={f} />)}</ul>}
              {list.length === 0 && <p className="muted">None of them has a fix yet.</p>}
              {!showAll && list.length > FIRST && <div><Button size="small" onClick={() => setShowAll(true)}>Show all {list.length}</Button></div>}
              {showAll && scan.omitted > 0 && <p className="muted">{plural(scan.omitted, 'less severe one', 'less severe ones')} not listed.</p>}
            </>
          )}
        </>
      )}
    </section>
  );
}

export default ImageVulnerabilities;
