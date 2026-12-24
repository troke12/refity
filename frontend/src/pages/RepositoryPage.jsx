import { useState, useEffect } from 'react';
import { useParams, Link, useNavigate } from 'react-router-dom';
import { groupsAPI, repositoriesAPI } from '../services/api';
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
                <button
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
                </button>
              </div>
              <small>List of tags for this repository</small>
            </div>
          </div>
          <div className="card-body">
            {data?.tags && data.tags.length > 0 ? (
              <div className="table-responsive">
                <table className="table table-hover">
                  <thead>
                    <tr>
                      <th>Tag</th>
                      <th>Size</th>
                      <th>Date Created</th>
                      <th>Docker pull</th>
                      <th>Actions</th>
                    </tr>
                  </thead>
                  <tbody>
                    {data.tags.map((tag) => (
                      <tr key={tag.name}>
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
                        <td data-label="Actions">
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
                        </td>
                      </tr>
                    ))}
                  </tbody>
                </table>
              </div>
            ) : (
              <p className="text-muted mb-0">No tags found for this repository.</p>
            )}
          </div>
        </div>
      </div>
      
      <Footer />
    </div>
  );
}

export default RepositoryPage;

