import { useEffect, useState } from 'react';
import { authAPI } from '../services/api';
import { Button, Notice, PasswordInput } from '../components/ui';
import ContainerYard from '../components/ContainerYard';
import Logo from '../components/Logo';

function Login({ onLogin }) {
  const [username, setUsername] = useState('');
  const [password, setPassword] = useState('');
  const [visible, setVisible] = useState(false);
  const [isLoading, setIsLoading] = useState(false);
  const [error, setError] = useState('');

  useEffect(() => {
    document.title = 'Sign in · Refity';
  }, []);

  const submit = async (e) => {
    e.preventDefault();
    setIsLoading(true);
    setError('');
    try {
      await authAPI.login(username, password);
      onLogin();
    } catch (err) {
      const status = err.response?.status;
      if (status === 401) setError('Wrong username or password.');
      else if (status === 429) setError('Too many attempts. Wait a few minutes, then try again.');
      else setError('The server cannot be reached. Try again in a moment.');
      setIsLoading(false);
    }
  };

  return (
    <div className="login">
      <div className="login-scene">
        <p>Your Docker images,<br />on your own storage.</p>
        <ContainerYard />
      </div>
      <main className="login-panel">
        <form onSubmit={submit}>
          <Logo size={30} />
          <h1>Sign in to the registry</h1>
          {error && <Notice>{error}</Notice>}
          <label className="field">
            <span>Username</span>
            <input
              className="input"
              value={username}
              onChange={(e) => setUsername(e.target.value)}
              autoComplete="username"
              autoCapitalize="none"
              spellCheck="false"
              required
              autoFocus
            />
          </label>
          <div className="field">
            <label htmlFor="password">Password</label>
            <PasswordInput
              id="password"
              value={password}
              onChange={(e) => setPassword(e.target.value)}
              autoComplete="current-password"
              required
              visible={visible}
              onToggle={() => setVisible(!visible)}
            />
          </div>
          <Button type="submit" variant="primary" className="btn-block" busy={isLoading}>
            {isLoading ? 'Signing in' : 'Sign in'}
          </Button>
        </form>
      </main>
    </div>
  );
}

export default Login;
