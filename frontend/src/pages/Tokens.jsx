import { useCallback, useEffect, useState } from 'react';
import { Plus } from 'lucide-react';
import { tokensAPI } from '../services/api';
import { formatDate, timeAgo } from '../utils/formatDate';
import { errorMessage, plural, registryHost } from '../utils/image';
import { Button, Command, Dialog, Notice, SkeletonRows } from '../components/ui';
import { useFeedback } from '../components/Feedback';
import Shell from '../components/Shell';

const toList = (text) => text.split(/[\s,]+/).filter(Boolean);
const VALIDITY = [[0, 'No end date'], [30, '30 days'], [90, '90 days'], [365, '1 year']];

function CreateTokenDialog({ onClose, onCreated }) {
  const [name, setName] = useState('');
  const [canPush, setCanPush] = useState(false);
  const [repositories, setRepositories] = useState('');
  const [days, setDays] = useState(0);
  const [error, setError] = useState('');
  const [isSaving, setIsSaving] = useState(false);

  const submit = async () => {
    setIsSaving(true);
    setError('');
    try {
      onCreated(await tokensAPI.create({ name: name.trim(), can_push: canPush, repositories: toList(repositories), expires_days: days }));
    } catch (e) {
      setError(errorMessage(e));
      setIsSaving(false);
    }
  };

  return (
    <Dialog
      title="New token"
      onClose={onClose}
      onSubmit={submit}
      footer={(
        <>
          <Button onClick={onClose}>Cancel</Button>
          <Button type="submit" variant="primary" busy={isSaving} disabled={!name.trim() || toList(repositories).length === 0}>Create token</Button>
        </>
      )}
    >
      {error && <Notice>{error}</Notice>}
      <label className="field">
        <span>Name</span>
        <input className="input" value={name} onChange={(e) => setName(e.target.value)} placeholder="jenkins" data-autofocus autoComplete="off" spellCheck="false" />
        <small>The machine that uses it. The history shows this name.</small>
      </label>
      <fieldset className="choices">
        <legend>May</legend>
        <label className="checkbox"><input type="radio" name="rights" checked={!canPush} onChange={() => setCanPush(false)} /><span>Pull only, for servers</span></label>
        <label className="checkbox"><input type="radio" name="rights" checked={canPush} onChange={() => setCanPush(true)} /><span>Push and pull, for build machines</span></label>
      </fieldset>
      <label className="field">
        <span>In these repositories</span>
        <input className="input" value={repositories} onChange={(e) => setRepositories(e.target.value)} placeholder="mygroup/*" autoComplete="off" spellCheck="false" />
        <small>mygroup/* is a whole group and * is everything. Separate several with commas.</small>
      </label>
      <label className="field">
        <span>Valid for</span>
        <select className="input" value={days} onChange={(e) => setDays(Number(e.target.value))}>
          {VALIDITY.map(([value, label]) => <option key={value} value={value}>{label}</option>)}
        </select>
      </label>
    </Dialog>
  );
}

function SecretDialog({ created, onClose }) {
  const { token, secret } = created;
  return (
    <Dialog title={`Token for ${token.name}`} onClose={onClose} onSubmit={onClose} footer={<Button type="submit" variant="primary">I have saved it</Button>}>
      <Notice kind="warning">Copy it now. It is not shown again.</Notice>
      <Command text={secret} />
      <p>Sign in with it on the machine. The token is the password:</p>
      <Command text={`docker login ${registryHost()} -u ${token.name}`} />
      <p className="muted">In a script, pass it without a prompt: <code>echo &quot;$TOKEN&quot; | docker login {registryHost()} -u {token.name} --password-stdin</code></p>
    </Dialog>
  );
}

function Tokens() {
  const { confirm, toast } = useFeedback();
  const [tokens, setTokens] = useState(null);
  const [error, setError] = useState('');
  const [isCreating, setIsCreating] = useState(false);
  const [created, setCreated] = useState(null);

  const load = useCallback(() => tokensAPI.list()
    .then((r) => { setTokens(r.tokens); setError(''); })
    .catch((e) => setError(errorMessage(e))), []);
  useEffect(() => { load(); }, [load]);

  const revoke = async (token) => {
    const yes = await confirm({
      title: `Revoke ${token.name}`,
      body: <p>The machine that uses this token can no longer {token.can_push ? 'push or pull' : 'pull'}, starting now. {token.last_used_at ? `It was last used ${timeAgo(token.last_used_at)}.` : 'It was never used.'}</p>,
      confirmLabel: 'Revoke token',
    });
    if (!yes) return;
    try {
      await tokensAPI.delete(token.id);
      toast(`Revoked ${token.name}.`);
    } catch (e) {
      toast(`${token.name} was not revoked: ${errorMessage(e)}`, { error: true });
    }
    load();
  };

  const isExpired = (t) => t.expires_at && new Date(t.expires_at) <= new Date();
  const create = <Button variant="primary" icon={Plus} onClick={() => setIsCreating(true)}>New token</Button>;

  return (
    <Shell title="Tokens" summary="Passwords for machines. Each one is limited to what it needs and can be revoked on its own." actions={tokens?.length > 0 && create}>
      {error && <Notice action={<Button size="small" onClick={load}>Try again</Button>}>The tokens could not be loaded: {error}</Notice>}
      {!tokens && !error && <SkeletonRows />}
      {tokens?.length === 0 && (
        <div className="empty">
          <h2>No tokens yet</h2>
          <p>Give every build server and every machine that pulls its own token instead of the admin password. If one leaks, you revoke that one and nothing else stops.</p>
          <div>{create}</div>
        </div>
      )}
      {tokens?.length > 0 && (
        <div className="table-frame">
          <table className="table">
            <thead><tr><th>Name</th><th className="wide">May</th><th className="wide">Repositories</th><th className="wide">Last used</th><th className="wide">Valid until</th><th><span className="sr-only">Actions</span></th></tr></thead>
            <tbody>
              {tokens.map((t) => (
                <tr key={t.id}>
                  <td>
                    <strong className="tag-name">{t.name}</strong>
                    <small className="narrow">{t.can_push ? 'Push and pull' : 'Pull'} in {t.repositories.join(', ')}, {t.last_used_at ? `used ${timeAgo(t.last_used_at)}` : 'never used'}{isExpired(t) && ', expired'}</small>
                  </td>
                  <td className="wide">{t.can_push ? 'Push and pull' : 'Pull'}</td>
                  <td className="wide patterns" title={t.repositories.join(', ')}>
                    {t.repositories.includes('*') ? 'All' : t.repositories.slice(0, 2).join(', ')}
                    {!t.repositories.includes('*') && t.repositories.length > 2 && ` and ${plural(t.repositories.length - 2, 'more', 'more')}`}
                  </td>
                  <td className="wide" title={t.last_used_at ? `${formatDate(t.last_used_at)} from ${t.last_used_ip}` : undefined}>{t.last_used_at ? timeAgo(t.last_used_at) : <span className="muted">Never</span>}</td>
                  <td className="wide">{isExpired(t) ? <span className="is-error">Expired</span> : t.expires_at ? formatDate(t.expires_at) : <span className="muted">No end</span>}</td>
                  <td className="actions"><Button size="small" variant="delete" onClick={() => revoke(t)} aria-label={`Revoke ${t.name}`}>Revoke</Button></td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      )}
      {isCreating && <CreateTokenDialog onClose={() => setIsCreating(false)} onCreated={(result) => { setIsCreating(false); setCreated(result); load(); }} />}
      {created && <SecretDialog created={created} onClose={() => setCreated(null)} />}
    </Shell>
  );
}

export default Tokens;
