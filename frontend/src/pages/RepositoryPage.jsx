import { useCallback, useEffect, useState } from 'react';
import { Link, useNavigate, useParams } from 'react-router-dom';
import { ArrowLeftRight, GitCompareArrows, RefreshCw, Tag, Trash2, X } from 'lucide-react';
import { groupsAPI, repositoriesAPI, isAdmin } from '../services/api';
import { formatBytes } from '../utils/formatBytes';
import { formatDate, timeAgo } from '../utils/formatDate';
import { errorMessage, plural, registryHost } from '../utils/image';
import { ActionMenu, Button, Command, CopyButton, IconButton, Notice, Pager, SearchField, SkeletonRows } from '../components/ui';
import { UNGROUPED, fullNameOf, repositoryLink, titleOf, trashNote, useDeleteRepository } from '../components/RepositoryTable';
import MoveTagDialog from '../components/MoveTagDialog';
import { useFeedback } from '../components/Feedback';
import DigestMark from '../components/DigestMark';
import Shell from '../components/Shell';

const PAGE_SIZE = 50;

function TagList({ names }) {
  const shown = names.slice(0, 24);
  return (
    <ul className="tag-list">
      {shown.map((n) => <li key={n}>{n}</li>)}
      {names.length > shown.length && <li className="more">and {names.length - shown.length} more</li>}
    </ul>
  );
}

function RepositoryPage() {
  const { groupName: group, repoName: name } = useParams();
  const fullName = fullNameOf(group, name);
  const navigate = useNavigate();
  const { confirm, toast } = useFeedback();
  const deleteRepository = useDeleteRepository();
  const admin = isAdmin();

  const [tags, setTags] = useState(null);
  const [error, setError] = useState('');
  const [isRefreshing, setIsRefreshing] = useState(false);
  const [search, setSearch] = useState('');
  const [page, setPage] = useState(0);
  const [selected, setSelected] = useState(() => new Set());
  const [hovered, setHovered] = useState(null);
  const [progress, setProgress] = useState('');
  const [moving, setMoving] = useState(null); // the tag whose image another tag should point at

  const load = useCallback(async () => {
    try {
      setTags((await groupsAPI.getTags(group, name)).tags || []);
      setError('');
    } catch (e) {
      setError(errorMessage(e));
    }
  }, [group, name]);

  useEffect(() => {
    setTags(null);
    setSearch('');
    setPage(0);
    setSelected(new Set());
    load();
  }, [load]);

  const refresh = async () => {
    setIsRefreshing(true);
    await load();
    setIsRefreshing(false);
  };

  const all = tags || [];
  const home = repositoryLink(group, name);
  // The older one first, so the comparison reads as what changed since.
  const compareLink = (a, b) => {
    const [from, to] = a.created_at <= b.created_at ? [a, b] : [b, a];
    return `${home}/compare?${new URLSearchParams({ from: from.name, to: to.name })}`;
  };
  const image = `${registryHost()}/${fullName}`;
  const busy = progress !== '';
  const tagsOf = (digest) => all.filter((t) => t.digest === digest).map((t) => t.name);
  const usage = new Map();
  all.forEach((t) => usage.set(t.digest, (usage.get(t.digest) || 0) + 1));

  const query = search.trim().toLowerCase();
  const matching = query ? all.filter((t) => t.name.toLowerCase().includes(query) || t.digest?.includes(query)) : all;
  const pageCount = Math.max(1, Math.ceil(matching.length / PAGE_SIZE));
  const currentPage = Math.min(page, pageCount - 1);
  const visible = matching.slice(currentPage * PAGE_SIZE, (currentPage + 1) * PAGE_SIZE);
  // Selected tags stay selected on other pages, but never while a search hides them.
  const selection = matching.filter((t) => selected.has(t.name));
  const selectedHere = visible.filter((t) => selected.has(t.name)).length;

  const select = (list, on) => {
    const next = new Set(selected);
    list.forEach((t) => (on ? next.add(t.name) : next.delete(t.name)));
    setSelected(next);
  };

  // Runs one request per target, keeps what failed selected and reports the result.
  const run = async (targets, request, namesOf, done) => {
    const failed = [];
    const left = new Set(selected);
    for (const [i, tag] of targets.entries()) {
      setProgress(targets.length > 1 ? `Deleting ${i + 1} of ${targets.length}` : 'Deleting');
      try {
        await request(tag);
        namesOf(tag).forEach((n) => left.delete(n));
      } catch (e) {
        failed.push(`${tag.name}: ${errorMessage(e)}`);
      }
    }
    setSelected(left);
    if (failed.length > 0) {
      toast(`${failed.length} of ${targets.length} failed. ${failed.slice(0, 3).join('; ')}`, { error: true });
    } else {
      toast(done);
    }
    await load();
    setProgress('');
  };

  const removeTags = async (targets) => {
    const names = targets.map((t) => t.name);
    const note = await trashNote();
    const yes = await confirm({
      title: `Remove ${plural(names.length, 'tag')}`,
      body: <><TagList names={names} /><p>Only the names go. The images stay and can still be pulled by digest. {names.length === 1 ? note : note.replace('restore it', 'restore them')}</p></>,
      confirmLabel: names.length === 1 ? 'Remove tag' : 'Remove tags',
    });
    if (yes) await run(targets, (t) => repositoriesAPI.deleteTag(fullName, t.name), (t) => [t.name], `Removed ${plural(names.length, 'tag')}.`);
  };

  const deleteImages = async (chosen) => {
    // One request per image: deleting it takes all of its tags, also those that are not selected.
    const targets = [...new Map(chosen.map((t) => [t.digest, t])).values()];
    const names = targets.flatMap((t) => tagsOf(t.digest));
    const note = await trashNote();
    const yes = await confirm({
      title: `Delete ${plural(targets.length, 'image')}`,
      body: (
        <>
          <TagList names={names} />
          <p>
            {names.length === 1 ? 'This tag stops working' : `All ${names.length} tags stop working`} and the
            {targets.length === 1 ? ' image' : ' images'} can no longer be pulled. {targets.length === 1 ? note : note.replace('restore it', 'restore them')}
          </p>
        </>
      ),
      confirmLabel: targets.length === 1 ? 'Delete image' : 'Delete images',
    });
    if (yes) await run(targets, (t) => repositoriesAPI.deleteArtifact(fullName, t.digest), (t) => tagsOf(t.digest), `Deleted ${plural(targets.length, 'image')}.`);
  };

  return (
    <Shell
      title={fullName}
      heading={titleOf(name)}
      crumbs={[{ to: '/', label: 'Registry' }, { to: `/group/${encodeURIComponent(group)}`, label: group }]}
      summary={tags && `${plural(all.length, 'tag')} on ${plural(usage.size, 'image')}`}
      actions={(
        <>
          <Button icon={RefreshCw} busy={isRefreshing} onClick={refresh}>Refresh</Button>
          {admin && name !== UNGROUPED && (
            <ActionMenu
              label="Repository actions"
              items={[{
                label: 'Delete repository',
                icon: Trash2,
                danger: true,
                onSelect: async () => {
                  if (await deleteRepository(fullName, all.length)) navigate(`/group/${encodeURIComponent(group)}`);
                },
              }]}
            />
          )}
        </>
      )}
    >
      {error && <Notice action={<Button size="small" onClick={refresh}>Try again</Button>}>The tags could not be loaded: {error}</Notice>}
      {!tags && !error && <SkeletonRows rows={8} />}
      {tags?.length === 0 && (
        <div className="empty">
          <h2>No tags</h2>
          {name === UNGROUPED ? <p>Every image in {group} belongs to a repository.</p> : (
            <>
              <p>Push an image to this repository to see it here.</p>
              <Command text={`docker push ${image}:v1`} />
            </>
          )}
        </div>
      )}
      {all.length > 0 && (
        <>
          <div className="toolbar">
            <SearchField label="Find a tag or digest" value={search} onChange={(v) => { setSearch(v); setPage(0); }} />
            {query && <span className="muted">{plural(matching.length, 'match', 'matches')}</span>}
            <Command text={`docker pull ${image}:${(all.find((t) => t.name === 'latest') || all[0]).name}`} />
          </div>
          {visible.length === 0 && <p className="no-match">No tag matches “{search}”.</p>}
          {visible.length > 0 && (
            <div className="table-frame">
              <table className="table">
                <thead>
                  <tr>
                    {admin && (
                      <th className="check">
                        <input
                          type="checkbox"
                          aria-label="Select all tags on this page"
                          checked={selectedHere === visible.length}
                          ref={(el) => { if (el) el.indeterminate = selectedHere > 0 && selectedHere < visible.length; }}
                          disabled={busy}
                          onChange={(e) => select(visible, e.target.checked)}
                        />
                      </th>
                    )}
                    <th>Tag</th>
                    <th className="wide">Image</th>
                    <th className="num wide">Size</th>
                    <th className="wide">Pushed</th>
                    <th className="wide" title="Last pull of the image, with any of its tags">Last pull</th>
                    <th><span className="sr-only">Actions</span></th>
                  </tr>
                </thead>
                <tbody onMouseLeave={() => setHovered(null)}>
                  {visible.map((tag) => {
                    const shared = usage.get(tag.digest);
                    const classes = [
                      selected.has(tag.name) && 'is-selected',
                      hovered === tag.digest && shared > 1 && 'is-same',
                    ].filter(Boolean).join(' ');
                    return (
                      <tr key={tag.name} className={classes || undefined} onMouseEnter={() => setHovered(tag.digest)}>
                        {admin && (
                          <td className="check">
                            <input type="checkbox" aria-label={`Select ${tag.name}`} checked={selected.has(tag.name)} disabled={busy} onChange={(e) => select([tag], e.target.checked)} />
                          </td>
                        )}
                        <td>
                          <div className="identity">
                            <DigestMark digest={tag.digest} />
                            <div>
                              <Link className="tag-name" to={`${home}/image/${encodeURIComponent(tag.name)}`}>{tag.name}</Link>
                              <small className="narrow">{formatBytes(tag.size)}, {timeAgo(tag.created_at)}{shared > 1 && `, shared by ${shared} tags`}</small>
                            </div>
                          </div>
                        </td>
                        <td className="wide">
                          <code className="digest" title={tag.digest}>{tag.digest?.slice(7, 19)}</code>
                          {shared > 1 && <span className="shared" title={tagsOf(tag.digest).join(', ')}>{shared} tags</span>}
                        </td>
                        <td className="num wide">{formatBytes(tag.size)}</td>
                        <td className="wide" title={formatDate(tag.created_at)}>{timeAgo(tag.created_at)}</td>
                        <td className="wide" title={tag.last_pull_at ? `${formatDate(tag.last_pull_at)}, ${plural(tag.pulls, 'pull')}` : undefined}>
                          {tag.last_pull_at ? timeAgo(tag.last_pull_at) : <span className="muted">Never</span>}
                        </td>
                        <td className="actions">
                          <CopyButton text={`docker pull ${image}:${tag.name}`} label={`Copy pull command for ${tag.name}`} />
                          {admin && (
                            <ActionMenu
                              label={`Actions for ${tag.name}`}
                              disabled={busy}
                              items={[
                                { label: 'Point a tag here', hint: 'Promote or roll back', icon: ArrowLeftRight, onSelect: () => setMoving(tag) },
                                { label: 'Remove tag', hint: 'The image stays', icon: Tag, onSelect: () => removeTags([tag]) },
                                { label: 'Delete image', hint: shared > 1 ? `With all ${shared} tags` : 'With its tag', icon: Trash2, danger: true, onSelect: () => deleteImages([tag]) },
                              ]}
                            />
                          )}
                        </td>
                      </tr>
                    );
                  })}
                </tbody>
              </table>
            </div>
          )}
          <Pager label="Tag pages" page={currentPage} pageSize={PAGE_SIZE} total={matching.length} onPage={setPage} />
          {(selection.length > 0 || busy) && (
            <div className="selection-bar" role="region" aria-label="Selected tags">
              <strong aria-live="polite">{progress || `${selection.length} selected`}</strong>
              {selection.length === 2 && !busy && (
                <Button size="small" icon={GitCompareArrows} onClick={() => navigate(compareLink(...selection))}>Compare</Button>
              )}
              <Button size="small" icon={Tag} disabled={busy} onClick={() => removeTags(selection)}>Remove tags</Button>
              <Button size="small" variant="danger" icon={Trash2} busy={busy} onClick={() => deleteImages(selection)}>Delete images</Button>
              <IconButton label="Clear selection" icon={X} disabled={busy} onClick={() => setSelected(new Set())} />
            </div>
          )}
        </>
      )}
      {moving && (
        <MoveTagDialog
          repository={fullName}
          source={moving}
          tags={all}
          onClose={(moved) => { setMoving(null); if (moved) load(); }}
        />
      )}
    </Shell>
  );
}

export default RepositoryPage;
