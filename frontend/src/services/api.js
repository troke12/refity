import axios from 'axios';
import { jwtDecode } from 'jwt-decode';

// In production (docker), use relative URLs (nginx will proxy)
// In development, use localhost:5000
const API_BASE_URL = import.meta.env.VITE_API_URL || (import.meta.env.PROD ? '' : 'http://localhost:5000');

const api = axios.create({
  baseURL: API_BASE_URL,
  headers: {
    'Content-Type': 'application/json',
  },
});

// Add token to requests
api.interceptors.request.use(
  (config) => {
    const token = localStorage.getItem('token');
    if (token) {
      config.headers.Authorization = `Bearer ${token}`;
    }
    return config;
  },
  (error) => {
    return Promise.reject(error);
  }
);

// Handle auth errors
api.interceptors.response.use(
  (response) => response,
  (error) => {
    // A failed sign-in is also a 401: reloading would throw away the message the form is about to show.
    if (error.response?.status === 401 && error.config?.url !== '/api/auth/login') {
      localStorage.removeItem('token');
      window.location.href = '/login';
    }
    return Promise.reject(error);
  }
);

export const authAPI = {
  login: async (username, password) => {
    const response = await api.post('/api/auth/login', { username, password });
    if (response.data.token) {
      localStorage.setItem('token', response.data.token);
    }
    return response.data;
  },
  logout: async () => {
    // The server revokes the token; the local copy is dropped even if that call fails.
    try {
      await api.post('/api/auth/logout');
    } finally {
      localStorage.removeItem('token');
    }
  },
  me: async () => {
    const response = await api.get('/api/auth/me');
    return response.data;
  },
  changePassword: async (currentPassword, newPassword) => {
    const response = await api.put('/api/auth/password', {
      current_password: currentPassword,
      new_password: newPassword,
    });
    // Changing the password revokes every existing token; the response carries a fresh one.
    if (response.data.token) {
      localStorage.setItem('token', response.data.token);
    }
    return response.data;
  },
};

export const repositoriesAPI = {
  getAll: async () => {
    const response = await api.get('/api/repositories');
    return response.data;
  },
  create: async (name) => {
    const response = await api.post('/api/repositories', { name });
    return response.data;
  },
  delete: async (repoName) => {
    const response = await api.delete(`/api/repositories/${encodeURIComponent(repoName)}`);
    return response.data;
  },
  deleteTag: async (repoName, tagName) => {
    const response = await api.delete(`/api/repositories/${encodeURIComponent(repoName)}/tags/${encodeURIComponent(tagName)}`);
    return response.data;
  },
  image: async (repoName, ref) => {
    const response = await api.get(`/api/repositories/${encodeURIComponent(repoName)}/images/${encodeURIComponent(ref)}`);
    return response.data;
  },
  moveTag: async (repoName, tagName, source) => {
    const response = await api.put(`/api/repositories/${encodeURIComponent(repoName)}/tags/${encodeURIComponent(tagName)}`, { source });
    return response.data;
  },
  deleteArtifact: async (repoName, digest) => {
    const response = await api.delete(`/api/repositories/${encodeURIComponent(repoName)}/artifacts/${encodeURIComponent(digest)}`);
    return response.data;
  },
};

export const dashboardAPI = {
  get: async () => {
    const response = await api.get('/api/dashboard');
    return response.data;
  },
};

export const ftpAPI = {
  getUsage: async () => {
    try {
      const response = await api.get('/api/ftp/usage');
      // Check if response has error field
      if (response.data && response.data.error) {
        throw new Error(response.data.error);
      }
      return response.data;
    } catch (error) {
      // Re-throw with more context
      if (error.response) {
        // Server responded with error status
        const errorMsg = error.response.data?.error || error.response.statusText || 'Unknown error';
        throw new Error(`FTP Usage API error: ${errorMsg} (Status: ${error.response.status})`);
      } else if (error.request) {
        // Request made but no response
        throw new Error('FTP Usage API: No response from server');
      } else {
        // Something else happened
        throw error;
      }
    }
  },
};

export const groupsAPI = {
  getAll: async () => {
    const response = await api.get('/api/groups');
    return response.data;
  },
  create: async (name) => {
    const response = await api.post('/api/groups', { name });
    return response.data;
  },
  delete: async (groupName) => {
    const response = await api.delete(`/api/groups/${encodeURIComponent(groupName)}`);
    return response.data;
  },
  getRepositories: async (groupName) => {
    const response = await api.get(`/api/groups/${encodeURIComponent(groupName)}/repositories`);
    return response.data;
  },
  getTags: async (groupName, repoName) => {
    const response = await api.get(`/api/groups/${encodeURIComponent(groupName)}/repositories/${encodeURIComponent(repoName)}/tags`);
    return response.data;
  },
};

export const maintenanceAPI = {
  gcStatus: async (logAfter) => {
    const response = await api.get('/api/maintenance/gc', { params: { log_after: logAfter } });
    return response.data;
  },
  startGC: async ({ remove, untagged }) => {
    const response = await api.post('/api/maintenance/gc', null, { params: { remove, untagged } });
    return response.data;
  },
  tagPolicy: async () => {
    const response = await api.get('/api/maintenance/tag-policy');
    return response.data;
  },
  saveTagPolicy: async (policy) => {
    const response = await api.put('/api/maintenance/tag-policy', policy);
    return response.data;
  },
  gcSchedule: async () => {
    const response = await api.get('/api/maintenance/gc/schedule');
    return response.data;
  },
  saveGCSchedule: async (schedule) => {
    const response = await api.put('/api/maintenance/gc/schedule', schedule);
    return response.data;
  },
};

const data = (promise) => promise.then((response) => response.data);

export const usersAPI = {
  list: () => data(api.get('/api/users')),
  create: (user) => data(api.post('/api/users', user)),
  update: (id, changes) => data(api.put(`/api/users/${id}`, changes)),
  delete: (id) => data(api.delete(`/api/users/${id}`)),
};

export const tokensAPI = {
  list: () => data(api.get('/api/tokens')),
  create: (token) => data(api.post('/api/tokens', token)),
  delete: (id) => data(api.delete(`/api/tokens/${id}`)),
};

export const activityAPI = {
  list: (params) => data(api.get('/api/activity', { params })),
};

export const webhooksAPI = {
  list: () => data(api.get('/api/webhooks')),
  create: (hook) => data(api.post('/api/webhooks', hook)),
  update: (id, hook) => data(api.put(`/api/webhooks/${id}`, hook)),
  delete: (id) => data(api.delete(`/api/webhooks/${id}`)),
  test: (id) => data(api.post(`/api/webhooks/${id}/test`)),
};

export const trashAPI = {
  list: () => data(api.get('/api/trash')),
  setDays: (days) => data(api.put('/api/trash', { days })),
  empty: () => data(api.delete('/api/trash')),
  restore: (id) => data(api.post(`/api/trash/${id}/restore`)),
  delete: (id) => data(api.delete(`/api/trash/${id}`)),
};

export const vulnerabilitiesAPI = {
  get: () => data(api.get('/api/vulnerabilities')),
  save: (settings) => data(api.put('/api/vulnerabilities', settings)),
  createToken: () => data(api.post('/api/vulnerabilities/token')),
  scan: (repoName, ref) => data(api.post(`/api/repositories/${encodeURIComponent(repoName)}/images/${encodeURIComponent(ref)}/scan`)),
};

export const copyAPI = {
  get: () => data(api.get('/api/maintenance/copy')),
  save: (settings) => data(api.put('/api/maintenance/copy', settings)),
  start: () => data(api.post('/api/maintenance/copy')),
  stop: () => data(api.delete('/api/maintenance/copy')),
};

export const dockerHubAPI = {
  get: () => data(api.get('/api/maintenance/docker-hub')),
  save: (settings) => data(api.put('/api/maintenance/docker-hub', settings)),
};

export const backupsAPI = {
  get: () => data(api.get('/api/maintenance/backups')),
  save: (settings) => data(api.put('/api/maintenance/backups', settings)),
  start: () => data(api.post('/api/maintenance/backups')),
  download: (name) => data(api.get(`/api/maintenance/backups/${encodeURIComponent(name)}`, { responseType: 'blob' })),
};

// For hiding controls only: the server checks the role on every request.
export const isAdmin = () => {
  try {
    return jwtDecode(localStorage.getItem('token')).role === 'admin';
  } catch {
    return false;
  }
};

export const isAuthenticated = () => {
  const token = localStorage.getItem('token');
  if (!token) return false;
  
  try {
    const decoded = jwtDecode(token);
    const now = Date.now() / 1000;
    return decoded.exp > now;
  } catch {
    return false;
  }
};

export default api;

