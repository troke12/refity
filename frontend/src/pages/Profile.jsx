import { useEffect, useState } from 'react';
import { authAPI } from '../services/api';
import { errorMessage } from '../utils/image';
import { Button, Notice, PasswordInput } from '../components/ui';
import { useFeedback } from '../components/Feedback';
import Shell from '../components/Shell';

// Must match backend/internal/auth/password.go.
const MIN_PASSWORD_LENGTH = 12;
const MAX_PASSWORD_BYTES = 72;

function Profile() {
  const { toast } = useFeedback();
  const [user, setUser] = useState(null);
  const [current, setCurrent] = useState('');
  const [password, setPassword] = useState('');
  const [repeated, setRepeated] = useState('');
  const [visible, setVisible] = useState(false);
  const [isSaving, setIsSaving] = useState(false);
  const [error, setError] = useState('');

  useEffect(() => {
    authAPI.me().then(setUser).catch(() => setUser(null));
  }, []);

  const problem = () => {
    if ([...password].length < MIN_PASSWORD_LENGTH) return `The new password needs at least ${MIN_PASSWORD_LENGTH} characters.`;
    if (new TextEncoder().encode(password).length > MAX_PASSWORD_BYTES) return `The new password can be at most ${MAX_PASSWORD_BYTES} bytes long.`;
    if (password !== repeated) return 'The new passwords are not the same.';
    return '';
  };

  const submit = async (e) => {
    e.preventDefault();
    const found = problem();
    setError(found);
    if (found) return;
    setIsSaving(true);
    try {
      await authAPI.changePassword(current, password);
      toast('Password changed. Other sessions are signed out.');
      setCurrent('');
      setPassword('');
      setRepeated('');
    } catch (err) {
      setError(errorMessage(err));
    } finally {
      setIsSaving(false);
    }
  };

  return (
    <Shell
      title="Account"
      summary={user && <>Signed in as <strong>{user.username}</strong>, {user.role === 'admin' ? 'administrator' : 'can pull images'}</>}
    >
      <form className="settings settings-page" onSubmit={submit}>
        <h2>Change password</h2>
        <p>Docker clients and scripts that use this account need the new password too.</p>
        {error && <Notice>{error}</Notice>}
        <input type="text" name="username" autoComplete="username" value={user?.username || ''} readOnly hidden />
        <div className="field">
          <label htmlFor="current">Current password</label>
          <PasswordInput id="current" value={current} onChange={(e) => setCurrent(e.target.value)} autoComplete="current-password" required visible={visible} onToggle={() => setVisible(!visible)} />
        </div>
        <div className="field">
          <label htmlFor="new">New password</label>
          <PasswordInput id="new" value={password} onChange={(e) => setPassword(e.target.value)} autoComplete="new-password" required visible={visible} aria-describedby="new-help" />
          <small id="new-help">At least {MIN_PASSWORD_LENGTH} characters</small>
        </div>
        <div className="field">
          <label htmlFor="repeat">Repeat new password</label>
          <PasswordInput id="repeat" value={repeated} onChange={(e) => setRepeated(e.target.value)} autoComplete="new-password" required visible={visible} />
        </div>
        <Button type="submit" variant="primary" busy={isSaving}>Change password</Button>
      </form>
    </Shell>
  );
}

export default Profile;
