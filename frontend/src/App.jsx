import { BrowserRouter as Router, Routes, Route, Navigate } from 'react-router-dom';
import { useState, useEffect } from 'react';
import Login from './pages/Login';
import Dashboard from './pages/Dashboard';
import GroupPage from './pages/GroupPage';
import RepositoryPage from './pages/RepositoryPage';
import Cleanup from './pages/Cleanup';
import Profile from './pages/Profile';
import { FeedbackProvider } from './components/Feedback';
import { isAdmin, isAuthenticated } from './services/api';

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
          <Route path="/cleanup" element={auth ? (isAdmin() ? <Cleanup /> : <Navigate to="/" />) : <Navigate to="/login" />} />
          <Route path="/profile" element={auth ? <Profile /> : <Navigate to="/login" />} />
          <Route path="*" element={<Navigate to="/" />} />
        </Routes>
      </FeedbackProvider>
    </Router>
  );
}

export default App;

