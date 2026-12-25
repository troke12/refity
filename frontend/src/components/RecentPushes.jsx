import { Link } from 'react-router-dom';
import { formatDate, timeAgo } from '../utils/formatDate';
import { repositoryLink } from './RepositoryTable';
import DigestMark from './DigestMark';

const COUNT = 6;

function RecentPushes({ repositories }) {
  const recent = repositories
    .filter((r) => r.newest)
    .sort((a, b) => (a.newest.created_at < b.newest.created_at ? 1 : -1))
    .slice(0, COUNT);
  if (recent.length === 0) return null;
  return (
    <section className="recent" aria-labelledby="recent-title">
      <h2 id="recent-title">Recently pushed</h2>
      <ul>
        {recent.map(({ group, name, fullName, newest }) => (
          <li key={fullName}>
            <DigestMark digest={newest.digest} />
            <div>
              <Link className="row-link" to={repositoryLink(group, name)}><span className="in-group">{group}/</span>{name}</Link>
              <small title={formatDate(newest.created_at)}>{newest.name}, {timeAgo(newest.created_at)}</small>
            </div>
          </li>
        ))}
      </ul>
    </section>
  );
}

export default RecentPushes;
