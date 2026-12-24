function Logo({ size = 24 }) {
  return (
    <span className="logo">
      <svg width={size} height={size} viewBox="0 0 26 26" aria-hidden="true">
        <rect x="0" y="18" width="12" height="8" rx="1" fill="var(--box-rust)" />
        <rect x="14" y="18" width="12" height="8" rx="1" fill="var(--box-ochre)" />
        <rect x="0" y="9" width="26" height="8" rx="1" fill="var(--box-petrol)" />
        <rect x="0" y="0" width="12" height="8" rx="1" fill="var(--box-slate)" />
      </svg>
      Refity
    </span>
  );
}

export default Logo;
