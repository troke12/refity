import { useState, useEffect } from 'react';
import { useParams, Link, useNavigate } from 'react-router-dom';
import { groupsAPI, repositoriesAPI, isAdmin } from '../services/api';
import { formatBytes } from '../utils/formatBytes';
import { formatDate } from '../utils/formatDate';
import Navbar from '../components/Navbar';
import Footer from '../components/Footer';
import './RepositoryPage.css';

function getRegistryHost() {
  const fromEnv = import.meta.env.VITE_REGISTRY_URL;
  if (fromEnv) return fromEnv.replace(/\/$/, '');
  if (import.meta.env.PROD) return window.location.host;
  return 'localhost:5000';
}

const PAGE_SIZE = 50;

function RepositoryPage() {
  const { groupName, repoName } = useParams();
  const navigate = useNavigate();
  const decodedGroup = decodeURIComponent(groupName || '');
  const decodedRepo = decodeURIComponent(repoName || '');
  const [data, setData] = useState(null);
  const [isLoading, setIsLoading] = useState(true);
  const [isRefreshing, setIsRefreshing] = useState(false);
  const [copiedTag, setCopiedTag] = useState(null);
  const [isDeletingRepo, setIsDeletingRepo] = useState(false);
  const [busyTag, setBusyTag] = useState(null);
  const [search, setSearch] = useState('');
  const [page, setPage] = useState(0);
  const [selected, setSelected] = useState(() => new Set());
  const [progress, setProgress] = useState('');

  const loadData = async () => {
    try {
      const repoData = await groupsAPI.getTags(decodedGroup, decodedRepo);
      setData(repoData);
    } catch (error) {
      console.error('Failed to load repository data:', error);
    } finally {
      setIsLoading(false);
      setIsRefreshing(false);
    }
  };

  useEffect(() => {
    setSearch('');
    setPage(0);
    setSelected(new Set());
    loadData();
  }, [groupName, repoName]);

  const handleRefresh = () => {
    setIsRefreshing(true);
    loadData();
  };


  const registryHost = getRegistryHost();
  const fullImage = `${registryHost}/${decodedGroup}/${decodedRepo}`;

  const getDockerPullCmd = (tagName) => `docker pull ${fullImage}:${tagName}`;

  const handleCopyDockerPull = async (tagName) => {
    try {
      await navigator.clipboard.writeText(getDockerPullCmd(tagName));
      setCopiedTag(tagName);
      setTimeout(() => setCopiedTag(null), 2000);
    } catch (e) {
      console.error(e);
    }
  };

  const fullRepoName = `${decodedGroup}/${decodedRepo}`;

  // Tags of this repository that point at the same image as `tag`, itself included.
  const tagsOfImage = (tag) => (data?.tags || []).filter((t) => t.digest === tag.digest).map((t) => t.name);

  const deleteErrorMessage = (error) =>
    error.response?.data?.errors?.[0]?.message || error.message;

  const handleRemoveTag = async (tag) => {
    if (busyTag) return;
    if (!window.confirm(`Remove tag "${tag.name}"?\n\nOnly the tag is removed. The image stays in the registry and can still be pulled by digest. To remove the image itself, use "Delete image".`)) {
      return;
    }
    setBusyTag(tag.name);
    try {
      await repositoriesAPI.deleteTag(fullRepoName, tag.name);
    } catch (error) {
      console.error('Failed to remove tag:', error);
      alert('Failed to remove tag: ' + deleteErrorMessage(error));
    } finally {
      setBusyTag(null);
      loadData();
    }
  };

  const handleDeleteImage = async (tag) => {
    if (busyTag) return;
    const tags = tagsOfImage(tag);
    if (!window.confirm(`Delete this image and ${tags.length === 1 ? 'its tag' : `all ${tags.length} of its tags`}?\n\n${tags.join(', ')}\n\nIt can no longer be pulled. This cannot be undone.`)) {
      return;
    }
    setBusyTag(tag.name);
    try {
      await repositoriesAPI.deleteArtifact(fullRepoName, tag.digest);
    } catch (error) {
      console.error('Failed to delete image:', error);
      alert('Failed to delete image: ' + deleteErrorMessage(error));
    } finally {
      setBusyTag(null);
      loadData();
    }
  };

  const allTags = data?.tags || [];
  const query = search.trim().toLowerCase();
  const matching = query
    ? allTags.filter((t) => t.name.toLowerCase().includes(query) || t.digest?.includes(query))
    : allTags;
  const pageCount = Math.max(1, Math.ceil(matching.length / PAGE_SIZE));
  const currentPage = Math.min(page, pageCount - 1);
  const visible = matching.slice(currentPage * PAGE_SIZE, (currentPage + 1) * PAGE_SIZE);
  // Selected tags stay selected on other pages, but never while a search hides them.
  const selection = matching.filter((t) => selected.has(t.name));
  const allVisibleSelected = visible.length > 0 && visible.every((t) => selected.has(t.name));
  const admin = isAdmin();

  const select = (tags, on) => {
    const next = new Set(selected);
    tags.forEach((t) => (on ? next.add(t.name) : next.delete(t.name)));
    setSelected(next);
  };

  const handleBulk = async (deleteImages) => {
    if (busyTag) return;
    // One request per image: deleting it takes all of its tags, also those that are not selected.
    const targets = deleteImages
      ? [...new Map(selection.map((t) => [t.digest, t])).values()]
      : selection;
    const names = deleteImages ? targets.flatMap(tagsOfImage) : targets.map((t) => t.name);
    const shown = names.length > 20 ? `${names.slice(0, 20).join(', ')} and ${names.length - 20} more` : names.join(', ');
    if (!window.confirm(deleteImages
      ? `Delete ${targets.length} image(s) with ${names.length} tag(s)?\n\n${shown}\n\nThey can no longer be pulled. This cannot be undone.`
      : `Remove ${names.length} tag(s)?\n\n${shown}\n\nThe images stay and can still be pulled by digest.`)) {
      return;
    }
    const failed = [];
    const left = new Set(selected);
    for (const [i, tag] of targets.entries()) {
      setBusyTag(tag.name);
      setProgress(`Deleting ${i + 1} of ${targets.length}…`);
      try {
        if (deleteImages) await repositoriesAPI.deleteArtifact(fullRepoName, tag.digest);
        else await repositoriesAPI.deleteTag(fullRepoName, tag.name);
        (deleteImages ? tagsOfImage(tag) : [tag.name]).forEach((n) => left.delete(n));
      } catch (error) {
        failed.push(`${tag.name}: ${deleteErrorMessage(error)}`);
      }
    }
    setSelected(left);
    setBusyTag(null);
    setProgress(failed.length > 0 ? `${failed.length} of ${targets.length} failed. ${failed.slice(0, 5).join('; ')}` : '');
    loadData();
  };

  const handleDeleteRepository = async () => {
    if (isDeletingRepo) return;
    if (!window.confirm(`Delete this repository and all its tags?\n\nThis will also remove the folder from SFTP. This cannot be undone.`)) return;
    setIsDeletingRepo(true);
    try {
      await repositoriesAPI.delete(fullRepoName);
      navigate(`/group/${encodeURIComponent(decodedGroup)}`);
    } catch (error) {
      console.error('Failed to delete repository:', error);
      alert('Failed to delete repository: ' + (error.response?.data?.message || error.message));
    } finally {
      setIsDeletingRepo(false);
    }
  };

  if (isLoading) {
    return (
      <div className="d-flex justify-content-center align-items-center" style={{ minHeight: '100vh' }}>
        <div className="spinner-border text-primary" role="status">
          <span className="visually-hidden">Loading...</span>
        </div>
      </div>
    );
  }

  return (
    <div className="container-main">
      <Navbar onRefresh={handleRefresh} isRefreshing={isRefreshing} title={`${decodedGroup}/${decodedRepo}`} />

      <div className="container-fluid px-0">
        <div className="card">
          <div className="card-header">
            <div className="card-header-content">
              <div className="card-header-title">
                <Link to={`/group/${encodeURIComponent(decodedGroup)}`} className="nav-link-back">
                  <i className="bi bi-arrow-left"></i>
                </Link>
                <h5>
                  <i className="bi bi-box-seam"></i>
                  {decodedGroup}/{decodedRepo}
                </h5>
                {admin && <button
                  type="button"
                  onClick={handleDeleteRepository}
                  disabled={isDeletingRepo}
                  className="btn btn-link text-danger p-0 ms-2"
                  title="Delete repository"
                  aria-label="Delete repository"
                >
                  {isDeletingRepo ? (
                    <span className="spinner-border spinner-border-sm" style={{ width: '1rem', height: '1rem' }} aria-hidden="true" />
                  ) : (
                    <i className="bi bi-trash"></i>
                  )}
                </button>}
              </div>
              <small>List of tags for this repository</small>
            </div>
          </div>
          <div className="card-body">
            {allTags.length > 0 && (
              <div className="d-flex flex-wrap align-items-center gap-2 mb-3">
                <input
                  type="search"
                  className="form-control"
                  style={{ maxWidth: '20rem' }}
                  placeholder="Search tag or digest"
                  aria-label="Search tag or digest"
                  value={search}
                  onChange={(e) => { setSearch(e.target.value); setPage(0); }}
                />
                <span className="text-muted small me-auto">
                  {query ? `${matching.length} of ${allTags.length} tags` : `${allTags.length} tags`}
                </span>
                {selection.length > 0 && (
                  <>
                    <span className="small">{selection.length} selected</span>
                    <button type="button" className="btn btn-sm btn-outline-secondary" disabled={busyTag !== null} onClick={() => handleBulk(false)}>
                      Remove tags
                    </button>
                    <button type="button" className="btn btn-sm btn-danger" disabled={busyTag !== null} onClick={() => handleBulk(true)}>
                      Delete images
                    </button>
                  </>
                )}
              </div>
            )}
            <div aria-live="polite">{progress && <p className="small">{progress}</p>}</div>
            {visible.length > 0 ? (
              <div className="table-responsive">
                <table className="table table-hover">
                  <thead>
                    <tr>
                      {admin && (
                        <th>
                          <input
                            type="checkbox"
                            className="form-check-input"
                            aria-label="Select all tags on this page"
                            checked={allVisibleSelected}
                            disabled={busyTag !== null}
                            onChange={(e) => select(visible, e.target.checked)}
                          />
                        </th>
                      )}
                      <th>Tag</th>
                      <th>Size</th>
                      <th>Date Created</th>
                      <th>Docker pull</th>
                      {admin && <th>Actions</th>}
                    </tr>
                  </thead>
                  <tbody>
                    {visible.map((tag) => (
                      <tr key={tag.name}>
                        {admin && (
                          <td data-label="Select">
                            <input
                              type="checkbox"
                              className="form-check-input"
                              aria-label={`Select ${tag.name}`}
                              checked={selected.has(tag.name)}
                              disabled={busyTag !== null}
                              onChange={(e) => select([tag], e.target.checked)}
                            />
                          </td>
                        )}
                        <td data-label="Tag">
                          <span className="badge bg-primary">
                            <i className="bi bi-tag me-1"></i>
                            {tag.name}
                          </span>
                          <small className="d-block text-muted font-monospace mt-1" title={tag.digest}>
                            {tag.digest?.slice(0, 19)}
                          </small>
                        </td>
                        <td data-label="Size">{formatBytes(tag.size)}</td>
                        <td data-label="Date Created">
                          <small className="text-muted">
                            <i className="bi bi-calendar3 me-1"></i>
                            {formatDate(tag.created_at)}
                          </small>
                        </td>
                        <td data-label="Docker pull">
                          <div className="docker-pull-cell">
                            <code className="docker-pull-row-cmd">{getDockerPullCmd(tag.name)}</code>
                            <button
                              type="button"
                              className="btn btn-sm btn-outline-primary"
                              onClick={() => handleCopyDockerPull(tag.name)}
                              title="Copy docker pull command"
                            >
                              {copiedTag === tag.name ? <i className="bi bi-check2"></i> : <i className="bi bi-clipboard"></i>}
                              {copiedTag === tag.name ? ' Copied' : ' Copy'}
                            </button>
                          </div>
                        </td>
                        {admin && <td data-label="Actions">
                          <div className="d-flex gap-2">
                            <button
                              type="button"
                              onClick={() => handleRemoveTag(tag)}
                              disabled={busyTag !== null}
                              className="btn btn-sm btn-outline-secondary text-nowrap"
                              title="Remove only this tag; the image stays"
                            >
                              Remove tag
                            </button>
                            <button
                              type="button"
                              onClick={() => handleDeleteImage(tag)}
                              disabled={busyTag !== null}
                              className="btn btn-sm btn-danger text-nowrap"
                              title="Delete the image and all its tags"
                            >
                              {busyTag === tag.name ? 'Working…' : 'Delete image'}
                            </button>
                          </div>
                        </td>}
                      </tr>
                    ))}
                  </tbody>
                </table>
              </div>
            ) : (
              <p className="text-muted mb-0">{query ? 'No tag matches this search.' : 'No tags found for this repository.'}</p>
            )}
            {pageCount > 1 && (
              <nav className="d-flex align-items-center justify-content-end gap-2 mt-3" aria-label="Tag pages">
                <button type="button" className="btn btn-sm btn-outline-primary" disabled={currentPage === 0} onClick={() => setPage(currentPage - 1)}>
                  Previous
                </button>
                <span className="small">Page {currentPage + 1} of {pageCount}</span>
                <button type="button" className="btn btn-sm btn-outline-primary" disabled={currentPage === pageCount - 1} onClick={() => setPage(currentPage + 1)}>
                  Next
                </button>
              </nav>
            )}
          </div>
        </div>
      </div>
      
      <Footer />
    </div>
  );
}

export default RepositoryPage;

