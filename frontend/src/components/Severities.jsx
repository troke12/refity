const LEVELS = ['critical', 'high', 'medium', 'low'];

// The numbers per severity, without the ones that are zero.
function Severities({ counts }) {
  return (
    <span className="severities">
      {LEVELS.filter((l) => counts[l] > 0).map((l) => <span key={l} className={`severity is-${l}`}>{counts[l].toLocaleString('en')} {l}</span>)}
    </span>
  );
}

export default Severities;
