// The login illustration: containers stacked in bays. Everything is derived from a fixed seed, so it
// looks the same on every visit.
const PAINT = ['rust', 'ochre', 'petrol', 'navy', 'moss', 'bone', 'slate', 'plum'];
const HEIGHTS = [5, 8, 6, 10, 7, 4];
const W = 94; // a 20 ft box
const H = 41;
const GAP = 3;

function random(seed) {
  let a = seed;
  return () => {
    a = (a + 0x6d2b79f5) | 0;
    let t = Math.imul(a ^ (a >>> 15), 1 | a);
    t = (t + Math.imul(t ^ (t >>> 7), 61 | t)) ^ t;
    return ((t ^ (t >>> 14)) >>> 0) / 4294967296;
  };
}

function Box({ x, y, wide, paint, label }) {
  const width = wide ? W * 2 + GAP : W;
  return (
    <g transform={`translate(${x} ${y})`}>
      <rect width={width} height={H} rx="2" fill={`var(--box-${paint})`} />
      <rect x="5" y="5" width={width - 10} height={H - 10} fill="url(#ribs)" />
      <path d={`M0 ${H - 1.5}H${width}`} stroke="#000" strokeOpacity="0.28" strokeWidth="3" />
      {label && (
        <text x={width - 12} y="25" textAnchor="end" className={paint === 'bone' || paint === 'ochre' ? 'yard-label dark' : 'yard-label'}>
          {label}
        </text>
      )}
    </g>
  );
}

const next = random(20);
const hex = () => Math.floor(next() * 0xffffff).toString(16).padStart(6, '0');
const total = Math.max(...HEIGHTS);
const bays = HEIGHTS.map((height, bay) => {
  let last = '';
  const pick = () => {
    let paint = last;
    while (paint === last) paint = PAINT[Math.floor(next() * PAINT.length)];
    last = paint;
    return paint;
  };
  const rows = [];
  for (let level = 0; level < height; level += 1) {
    const x = bay * (W * 2 + GAP * 3);
    const y = (total - 1 - level) * (H + 1);
    rows.push(next() < 0.55
      ? [{ x, y, wide: true, paint: pick(), label: next() < 0.6 ? `sha256:${hex()}` : null }]
      : [{ x, y, paint: pick() }, { x: x + W + GAP, y, paint: pick() }]);
  }
  return rows;
});

function ContainerYard() {
  const width = HEIGHTS.length * (W * 2 + GAP * 3) - GAP * 2;
  return (
    <svg className="yard" viewBox={`0 0 ${width} ${total * (H + 1)}`} preserveAspectRatio="xMidYMax slice" aria-hidden="true">
      <defs>
        <pattern id="ribs" width="7" height="10" patternUnits="userSpaceOnUse">
          <rect width="3" height="10" fill="#000" fillOpacity="0.13" />
          <rect x="3" width="1" height="10" fill="#fff" fillOpacity="0.13" />
        </pattern>
      </defs>
      {bays.map((rows, bay) => rows.map((boxes, level) => (
        <g
          key={`${HEIGHTS[bay]}-${boxes[0].y}`}
          className={level === rows.length - 1 ? 'yard-top' : undefined}
          style={level === rows.length - 1 ? { animationDelay: `${bay * 70}ms` } : undefined}
        >
          {boxes.map((box) => <Box key={box.x} {...box} />)}
        </g>
      )))}
    </svg>
  );
}

export default ContainerYard;
