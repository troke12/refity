import { BrowserRouter as Router, Routes, Route, Navigate } from 'react-router-dom';
import { useState, useEffect } from 'react';
import Login from './pages/Login';
import Dashboard from './pages/Dashboard';
import GroupPage from './pages/GroupPage';
import RepositoryPage from './pages/RepositoryPage';
import Cleanup from './pages/Cleanup';
import Profile from './pages/Profile';
import ImagePage from './pages/ImagePage';
import ComparePage from './pages/ComparePage';
import Trash from './pages/Trash';
import Backups from './pages/Backups';
import DockerHub from './pages/DockerHub';
import SecondCopy from './pages/SecondCopy';
import Vulnerabilities from './pages/Vulnerabilities';
import Tokens from './pages/Tokens';
import Users from './pages/Users';
import Activity from './pages/Activity';
import Webhooks from './pages/Webhooks';
import { FeedbackProvider } from './components/Feedback';
import { isAdmin, isAuthenticated } from './services/api';

const ADMIN_PAGES = { '/cleanup': Cleanup, '/trash': Trash, '/backups': Backups, '/second-copy': SecondCopy, '/docker-hub': DockerHub, '/tokens': Tokens, '/users': Users, '/vulnerabilities': Vulnerabilities, '/activity': Activity, '/webhooks': Webhooks };

function App() {
  const [auth, setAuth] = useState(isAuthenticated());

  useEffect(() => {
    const checkAuth = () => {
      setAuth(isAuthenticated());
    };
    checkAuth();
    window.addEventListener('storage', checkAuth);
    return () => window.removeEventListener('storage', checkAuth);
  }, []);

  return (
    <Router>
      <FeedbackProvider>
        <Routes>
          <Route path="/login" element={auth ? <Navigate to="/" /> : <Login onLogin={() => setAuth(true)} />} />
          <Route path="/" element={auth ? <Dashboard /> : <Navigate to="/login" />} />
          <Route path="/group/:groupName" element={auth ? <GroupPage /> : <Navigate to="/login" />} />
          <Route path="/group/:groupName/repository/:repoName" element={auth ? <RepositoryPage /> : <Navigate to="/login" />} />
          <Route path="/group/:groupName/repository/:repoName/image/:reference" element={auth ? <ImagePage /> : <Navigate to="/login" />} />
          <Route path="/group/:groupName/repository/:repoName/compare" element={auth ? <ComparePage /> : <Navigate to="/login" />} />
          {Object.entries(ADMIN_PAGES).map(([path, Page]) => (
            <Route key={path} path={path} element={auth ? (isAdmin() ? <Page /> : <Navigate to="/" />) : <Navigate to="/login" />} />
          ))}
          <Route path="/profile" element={auth ? <Profile /> : <Navigate to="/login" />} />
          <Route path="*" element={<Navigate to="/" />} />
        </Routes>
      </FeedbackProvider>
    </Router>
  );
}

export default App;

