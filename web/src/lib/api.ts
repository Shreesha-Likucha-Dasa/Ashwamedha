const PIN_STORAGE_KEY = 'kiteedge_access_pin';

export function getStoredPin(): string {
  return localStorage.getItem(PIN_STORAGE_KEY) || '';
}

export function setStoredPin(pin: string): void {
  localStorage.setItem(PIN_STORAGE_KEY, pin.trim());
}

export function clearStoredPin(): void {
  localStorage.removeItem(PIN_STORAGE_KEY);
}

export class UnauthorizedError extends Error {
  constructor() {
    super('Unauthorized');
    this.name = 'UnauthorizedError';
  }
}

export async function apiFetch<T>(path: string, init: RequestInit = {}): Promise<T> {
  const pin = getStoredPin();
  const headers = new Headers(init.headers || {});
  if (pin) {
    headers.set('Authorization', `Bearer ${pin}`);
  }
  if (init.body && !(init.body instanceof FormData) && !headers.has('Content-Type')) {
    headers.set('Content-Type', 'application/json');
  }
  const res = await fetch(path, { ...init, headers });
  if (res.status === 401) {
    throw new UnauthorizedError();
  }
  if (!res.ok) {
    let msg = `Request failed (${res.status})`;
    try {
      const data = await res.json();
      if (data?.error) msg = data.error;
    } catch {
      // ignore non-json error bodies
    }
    throw new Error(msg);
  }
  return res.json() as Promise<T>;
}

export function wsUrl(path: string): string {
  const proto = window.location.protocol === 'https:' ? 'wss:' : 'ws:';
  const pin = encodeURIComponent(getStoredPin());
  const sep = path.includes('?') ? '&' : '?';
  return `${proto}//${window.location.host}${path}${sep}token=${pin}`;
}

export async function downloadBackup(): Promise<void> {
  const pin = getStoredPin();
  const res = await fetch('/api/system/export', {
    headers: pin ? { Authorization: `Bearer ${pin}` } : {},
  });
  if (!res.ok) throw new Error('Backup download failed');
  const blob = await res.blob();
  const cd = res.headers.get('Content-Disposition') || '';
  const match = cd.match(/filename="([^"]+)"/);
  const filename = match?.[1] || 'kite-edge-backup.tar.gz';
  const url = URL.createObjectURL(blob);
  const a = document.createElement('a');
  a.href = url;
  a.download = filename;
  document.body.appendChild(a);
  a.click();
  a.remove();
  URL.revokeObjectURL(url);
}

export async function downloadEventsLog(): Promise<void> {
  const pin = getStoredPin();
  const res = await fetch('/api/events/export', {
    headers: pin ? { Authorization: `Bearer ${pin}` } : {},
  });
  if (!res.ok) throw new Error('Event log download failed');
  const blob = await res.blob();
  const cd = res.headers.get('Content-Disposition') || '';
  const match = cd.match(/filename="([^"]+)"/);
  const filename = match?.[1] || 'kite-edge-events.log';
  const url = URL.createObjectURL(blob);
  const a = document.createElement('a');
  a.href = url;
  a.download = filename;
  document.body.appendChild(a);
  a.click();
  a.remove();
  URL.revokeObjectURL(url);
}
