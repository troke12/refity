import { useCallback, useEffect, useState } from 'react';
import { useNavigate, useParams } from 'react-router-dom';
import { ArrowLeftRight, GitCompareArrows } from 'lucide-react';
import { groupsAPI, repositoriesAPI, isAdmin } from '../services/api';
import { formatBytes } from '../utils/formatBytes';
import { formatDate, timeAgo } from '../utils/formatDate';
import { errorMessage, plural, registryHost } from '../utils/image';
import { commitOf, envMap, platformName, realLayers, settingsOf, stepText } from '../utils/inspect';
import { Button, Command, CopyButton, Notice, SkeletonRows } from '../components/ui';
import { fullNameOf, repositoryLink, titleOf } from '../components/RepositoryTable';
import DigestMark from '../components/DigestMark';
import MoveTagDialog from '../components/MoveTagDialog';
import Vulnerabilities from '../components/ImageVulnerabilities';
import Shell from '../components/Shell';

function Layers({ platform }) {
  const [showAll, setShowAll] = useState(false);
  const steps = platform.layers;
  const empty = steps.filter((l) => !l.digest).length;
  const largest = Math.max(1, ...steps.map((l) => l.size));
  const visible = showAll ? steps : steps.filter((l) => l.digest);
  return (
    <section className="block">
      <div className="block-head">
        <h2>{plural(steps.length - empty, 'layer')}</h2>
        {empty > 0 && (
          <label className="checkbox">
            <input type="checkbox" checked={showAll} onChange={(e) => setShowAll(e.target.checked)} />
            <span>Show steps without files</span>
          </label>
        )}
      </div>
      <ol className="layers">
        {visible.map((l, i) => {
          const text = stepText(l.created_by) || l.digest.slice(7, 19);
          return (
            <li key={`${i}-${l.digest}`} className={l.digest ? undefined : 'is-empty'}>
              <code title={text}>{text}</code>
              {l.digest && (
                <>
                  <span className="layer-bar" aria-hidden="true"><i style={{ width: `${(l.size / largest) * 100}%` }} /></span>
                  <span className="layer-size">{formatBytes(l.size)}</span>
                </>
              )}
            </li>
          );
        })}
      </ol>
    </section>
  );
}

function Pairs({ title, pairs }) {
  if (pairs.length === 0) return null;
  return (
    <section className="block">
      <h2>{title}</h2>
      <dl className="pairs">
        {pairs.map(([k, v]) => <div key={k}><dt>{k}</dt><dd>{v || <span className="muted">empty</span>}</dd></div>)}
      </dl>
    </section>
  );
}

function ImagePage() {
  const { groupName: group, repoName: name, reference } = useParams();
  const fullName = fullNameOf(group, name);
  const home = repositoryLink(group, name);
  const navigate = useNavigate();
  const [image, setImage] = useState(null);
  const [tags, setTags] = useState([]);
  const [selected, setSelected] = useState(0);
  const [moving, setMoving] = useState(false);
  const [error, setError] = useState('');

  const load = useCallback(async () => {
    setError('');
    try {
      const [info, list] = await Promise.all([repositoriesAPI.image(fullName, reference), groupsAPI.getTags(group, name)]);
      setImage(info);
      setTags(list.tags || []);
    } catch (e) {
      setError(e.response?.status === 404 ? 'This image does not exist any more.' : errorMessage(e));
    }
  }, [fullName, group, name, reference]);

  useEffect(() => { setImage(null); setSelected(0); load(); }, [load]);

  const byDigest = reference.startsWith('sha256:');
  const title = byDigest ? reference.slice(7, 19) : reference;
  const platform = image?.platforms[selected];
  const commit = platform && commitOf(platform);
  const others = tags.filter((t) => t.digest !== image?.digest);
  // The image pushed before this one is the usual thing to compare with.
  const previous = image && (others.find((t) => t.created_at <= (image.pushed_at || '')) || others[0]);
  const base = `${registryHost()}/${fullName}`;

  return (
    <Shell
      title={`${fullName}:${title}`}
      heading={<span className="image-title">{image && <DigestMark digest={image.digest} size={36} />}{title}</span>}
      crumbs={[
        { to: '/', label: 'Registry' },
        { to: `/group/${encodeURIComponent(group)}`, label: group },
        { to: home, label: titleOf(name) },
      ]}
      actions={image && (
        <>
          {!byDigest && previous && (
            <Button icon={GitCompareArrows} onClick={() => navigate(`${home}/compare?${new URLSearchParams({ from: previous.name, to: reference })}`)}>Compare</Button>
          )}
          {isAdmin() && !image.mirrored && <Button icon={ArrowLeftRight} onClick={() => setMoving(true)}>Point a tag here</Button>}
        </>
      )}
    >
      {error && <Notice action={<Button size="small" onClick={load}>Try again</Button>}>{error}</Notice>}
      {!image && !error && <SkeletonRows rows={8} />}
      {image && (
        <div className="image">
          <div className="image-main">
            {image.platforms.length > 1 && (
              <div className="segments" role="group" aria-label="Platform">
                {image.platforms.map((p, i) => (
                  <button key={p.digest} type="button" aria-pressed={i === selected} onClick={() => setSelected(i)}>{platformName(p)}</button>
                ))}
              </div>
            )}
            {!platform && <Notice kind="warning">{image.not_pulled > 0 ? 'Nobody has pulled this image completely yet, so only its name is stored.' : 'This image has no platforms that can be shown.'}</Notice>}
            {platform && image.not_pulled > 0 && <p className="muted">{plural(image.not_pulled, 'more platform')} on Docker Hub, stored once somebody pulls {image.not_pulled === 1 ? 'it' : 'them'}.</p>}
            {platform?.error && <Notice kind="warning">Some details of this image are missing: {platform.error}.</Notice>}
            {platform && !platform.error && <Pairs title="How it starts" pairs={settingsOf(platform)} />}
            {platform && <Vulnerabilities key={platform.digest} image={image} platform={platform} repository={fullName} onReload={load} />}
            {platform?.layers && realLayers(platform).length > 0 && <Layers platform={platform} />}
            {platform && !platform.error && (
              <>
                <Pairs title="Environment" pairs={[...envMap(platform)]} />
                <Pairs title="Labels" pairs={Object.entries(platform.labels).sort(([a], [b]) => a.localeCompare(b))} />
              </>
            )}
          </div>
          <aside className="facts">
            <Command text={`docker pull ${base}${byDigest ? '@' : ':'}${reference}`} />
            <dl>
              {platform && <div><dt>Platform</dt><dd>{image.platforms.length > 1 ? `${image.platforms.length} platforms` : platformName(platform)}</dd></div>}
              <div><dt>Size to download</dt><dd>{formatBytes(platform?.size ?? image.size)}</dd></div>
              {image.pushed_at && <div><dt>{image.mirrored ? 'Fetched' : 'Pushed'}</dt><dd title={formatDate(image.pushed_at)}>{timeAgo(image.pushed_at)}</dd></div>}
              {platform?.created && new Date(platform.created).getFullYear() > 1980 && <div><dt>Built</dt><dd title={formatDate(platform.created)}>{timeAgo(platform.created)}</dd></div>}
              <div>
                <dt>Pulls</dt>
                <dd>{image.pulls > 0 ? <>{image.pulls.toLocaleString('en')}, last <span title={formatDate(image.last_pull_at)}>{timeAgo(image.last_pull_at)}</span></> : 'Never pulled'}</dd>
              </div>
              {commit && <div><dt>Git commit</dt><dd>{commit.url ? <a href={commit.url} target="_blank" rel="noreferrer"><code>{commit.commit.slice(0, 12)}</code></a> : <code>{commit.commit.slice(0, 40)}</code>}</dd></div>}
              <div>
                <dt>Digest</dt>
                <dd className="fact-digest"><code>{image.pull_digest}</code><CopyButton text={`${base}@${image.pull_digest}`} label="Copy the image name with digest" /></dd>
              </div>
              {image.tags.length > 0 && <div><dt>Tags</dt><dd><ul className="tag-list">{image.tags.map((t) => <li key={t}>{t}</li>)}</ul></dd></div>}
            </dl>
          </aside>
        </div>
      )}
      {moving && (
        <MoveTagDialog
          repository={fullName}
          source={{ name: byDigest ? '' : reference, digest: image.digest }}
          tags={tags}
          onClose={(moved) => { setMoving(false); if (moved) load(); }}
        />
      )}
    </Shell>
  );
}

export default ImagePage;
