const PAINT = ['rust', 'ochre', 'petrol', 'navy', 'moss', 'bone', 'slate', 'plum'].map((c) => `var(--box-${c})`);

// A small container stack drawn from the digest: tags that point at the same image get the same stack.
function DigestMark({ digest, size = 30 }) {
  const hex = digest?.split(':')[1] || '';
  const byte = (i) => parseInt(hex.slice(i * 2, i * 2 + 2), 16) || 0;
  const boxes = [];
  for (let row = 0; row < 3; row += 1) {
    const y = row * 8;
    const first = PAINT[byte(row * 3) % 8];
    if (byte(row * 3 + 1) % 5 < 2) {
      boxes.push(<rect key={row} x="0" y={y} width="30" height="7" rx="0.8" fill={first} />);
    } else {
      boxes.push(<rect key={row} x="0" y={y} width="14.5" height="7" rx="0.8" fill={first} />);
      boxes.push(<rect key={`${row}b`} x="15.5" y={y} width="14.5" height="7" rx="0.8" fill={PAINT[byte(row * 3 + 2) % 8]} />);
    }
  }
  return (
    <svg className="digest-mark" width={size} height={(size * 23) / 30} viewBox="0 0 30 23" aria-hidden="true">
      {hex ? boxes : <rect x="0.5" y="0.5" width="29" height="22" rx="1.5" fill="none" stroke="var(--line-strong)" strokeDasharray="3 2.5" />}
    </svg>
  );
}

export default DigestMark;
