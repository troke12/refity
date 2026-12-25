// The address docker uses for this registry.
export function registryHost() {
  const configured = import.meta.env.VITE_REGISTRY_URL;
  if (configured) return configured.replace(/\/$/, '');
  return import.meta.env.PROD ? window.location.host : 'localhost:5000';
}

export function errorMessage(error) {
  const data = error.response?.data;
  // Most API errors are one line of plain text; anything longer is a proxy's error page.
  const text = typeof data === 'string' && data.length < 200 && !data.includes('<') ? data.trim() : '';
  return data?.errors?.[0]?.message || data?.message || text || error.message;
}

export const plural = (n, one, many = `${one}s`) => `${n.toLocaleString('en')} ${n === 1 ? one : many}`;
