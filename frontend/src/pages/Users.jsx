import { useCallback, useEffect, useState } from 'react';
import { KeyRound, Plus, Trash2, UserCog } from 'lucide-react';
import { authAPI, usersAPI } from '../services/api';
import { formatDate } from '../utils/formatDate';
import { errorMessage } from '../utils/image';
import { ActionMenu, Button, Dialog, Notice, PasswordInput, SkeletonRows } from '../components/ui';
import { useFeedback } from '../components/Feedback';
import Shell from '../components/Shell';

const ROLES = { admin: 'Administrator', user: 'Can pull' };

// Creates an account, or sets a new password when user is given.
function UserDialog({ user, onClose, onSaved }) {
  const [name, setName] = useState('');
  const [password, setPassword] = useState('');
  const [role, setRole] = useState('user');
  const [visible, setVisible] = useState(false);
  const [error, setError] = useState('');
  const [isSaving, setIsSaving] = useState(false);

  const submit = async () => {
    setIsSaving(true);
    setError('');
    try {
      if (user) await usersAPI.update(user.id, { password });
      else await usersAPI.create({ username: name.trim(), password, role });
      onSaved(user ? `New password set for ${user.username}.` : `Created ${name.trim()}.`);
    } catch (e) {
      setError(errorMessage(e));
      setIsSaving(false);
    }
  };

  return (
    <Dialog
      title={user ? `New password for ${user.username}` : 'New user'}
      onClose={onClose}
      onSubmit={submit}
      footer={(
        <>
          <Button onClick={onClose}>Cancel</Button>
          <Button type="submit" variant="primary" busy={isSaving} disabled={!password || (!user && !name.trim())}>{user ? 'Set password' : 'Create user'}</Button>
        </>
      )}
    >
      {error && <Notice>{error}</Notice>}
      {user && <p>{user.username} is signed out everywhere, and docker needs the new password.</p>}
      {!user && (
        <label className="field">
          <span>User name</span>
          <input className="input" value={name} onChange={(e) => setName(e.target.value)} data-autofocus autoComplete="off" spellCheck="false" />
        </label>
      )}
      <div className="field">
        <label htmlFor="user-password">Password</label>
        <PasswordInput id="user-password" value={password} onChange={(e) => setPassword(e.target.value)} autoComplete="new-password" visible={visible} onToggle={() => setVisible(!visible)} data-autofocus={user ? true : undefined} />
        <small>At least 12 characters. They can change it on their Account page.</small>
      </div>
      {!user && (
        <fieldset className="choices">
          <legend>Role</legend>
          <label className="checkbox"><input type="radio" name="role" checked={role === 'user'} onChange={() => setRole('user')} /><span>Can pull: sees and pulls every image</span></label>
          <label className="checkbox"><input type="radio" name="role" checked={role === 'admin'} onChange={() => setRole('admin')} /><span>Administrator: also pushes, deletes and changes settings</span></label>
        </fieldset>
      )}
    </Dialog>
  );
}

function Users() {
  const { confirm, toast } = useFeedback();
  const [users, setUsers] = useState(null);
  const [me, setMe] = useState(null);
  const [error, setError] = useState('');
  const [editing, setEditing] = useState(null); // 'new' or the user who gets a new password

  const load = useCallback(() => Promise.all([usersAPI.list(), authAPI.me()])
    .then(([r, self]) => { setUsers(r.users); setMe(self); setError(''); })
    .catch((e) => setError(errorMessage(e))), []);
  useEffect(() => { load(); }, [load]);

  const change = async (request, done) => {
    try {
      await request();
      toast(done);
    } catch (e) {
      toast(errorMessage(e), { error: true });
    }
    load();
  };

  const remove = async (user) => {
    const yes = await confirm({
      title: `Delete ${user.username}`,
      body: <p>{user.username} can no longer sign in, and docker on machines that use this account can no longer pull. Tokens keep working.</p>,
      confirmLabel: 'Delete user',
    });
    if (yes) change(() => usersAPI.delete(user.id), `Deleted ${user.username}.`);
  };

  const setRole = async (user, role) => {
    const yes = role !== 'admin' || await confirm({
      title: `Make ${user.username} an administrator`,
      body: <p>{user.username} can then push and delete images, manage accounts and change every setting.</p>,
      confirmLabel: 'Make administrator',
      danger: false,
    });
    if (yes) change(() => usersAPI.update(user.id, { role }), `${user.username} is now ${role === 'admin' ? 'an administrator' : 'limited to pulling'}.`);
  };

  return (
    <Shell title="Users" summary="People who sign in here. For machines, use tokens." actions={<Button variant="primary" icon={Plus} onClick={() => setEditing('new')}>New user</Button>}>
      {error && <Notice action={<Button size="small" onClick={load}>Try again</Button>}>The users could not be loaded: {error}</Notice>}
      {!users && !error && <SkeletonRows rows={3} />}
      {users && (
        <div className="table-frame">
          <table className="table">
            <thead><tr><th>User</th><th>Role</th><th className="wide">Created</th><th><span className="sr-only">Actions</span></th></tr></thead>
            <tbody>
              {users.map((u) => (
                <tr key={u.id}>
                  <td><strong className="tag-name">{u.username}</strong>{u.id === me?.id && <span className="shared">You</span>}</td>
                  <td>{ROLES[u.role] || u.role}</td>
                  <td className="wide">{formatDate(u.created_at)}</td>
                  <td className="actions">
                    {u.id !== me?.id && (
                      <ActionMenu
                        label={`Actions for ${u.username}`}
                        items={[
                          u.role === 'admin'
                            ? { label: 'Limit to pulling', icon: UserCog, onSelect: () => setRole(u, 'user') }
                            : { label: 'Make administrator', icon: UserCog, onSelect: () => setRole(u, 'admin') },
                          { label: 'Set new password', icon: KeyRound, onSelect: () => setEditing(u) },
                          { label: 'Delete user', icon: Trash2, danger: true, onSelect: () => remove(u) },
                        ]}
                      />
                    )}
                  </td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      )}
      {editing && (
        <UserDialog
          user={editing === 'new' ? null : editing}
          onClose={() => setEditing(null)}
          onSaved={(message) => { setEditing(null); toast(message); load(); }}
        />
      )}
    </Shell>
  );
}

export default Users;
