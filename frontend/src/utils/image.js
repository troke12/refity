// The address docker uses for this registry.
export function registryHost() {
  const configured = import.meta.env.VITE_REGISTRY_URL;
  if (configured) return configured.replace(/\/$/, '');
  return import.meta.env.PROD ? window.location.host : 'localhost:5000';
}

export const errorMessage = (error) =>
  error.response?.data?.errors?.[0]?.message || error.response?.data?.message || error.message;

export const plural = (n, one, many = `${one}s`) => `${n.toLocaleString('en')} ${n === 1 ? one : many}`;
