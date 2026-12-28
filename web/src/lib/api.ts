// Empty = same-origin (/api/...); set NEXT_PUBLIC_API_URL for cross-origin.
const API_URL = process.env.NEXT_PUBLIC_API_URL ?? '';

let accessToken: string | null = null;
let refreshing: Promise<string | null> | null = null;

export class ApiError extends Error {
  status: number;
  constructor(status: number, message: string) {
    super(message);
    this.name = 'ApiError';
    this.status = status;
  }
}

export interface User {
  id: number;
  email: string;
}

interface Tokens {
  access_token: string;
}

function setSession(t: Tokens): void {
  accessToken = t.access_token;
}

export function clearSession(): void {
  accessToken = null;
}

// Tabs share the rotation cookie, so serialize changes across the origin.
function withSessionLock<T>(run: () => Promise<T>): Promise<T> {
  return navigator.locks ? navigator.locks.request('chat-session', run) : run();
}

// refreshAccess swaps the refresh token for an access token (single-flight).
export function refreshAccess(): Promise<string | null> {
  if (!refreshing) {
    refreshing = withSessionLock(doRefresh).finally(() => {
      refreshing = null;
    });
  }
  return refreshing;
}

let onUnauthorized: (() => void) | null = null;

// setOnUnauthorized: callback for a failed mid-session refresh; null clears.
export function setOnUnauthorized(fn: (() => void) | null): void {
  onUnauthorized = fn;
}

async function doRefresh(): Promise<string | null> {
  const res = await fetch(`${API_URL}/api/refresh`, {
    method: 'POST',
    credentials: 'include',
  });
  if (res.status === 401) {
    clearSession();
    onUnauthorized?.();
    return null;
  }
  if (!res.ok) throw new ApiError(res.status, await errorMessage(res));
  const data = (await res.json()) as Tokens;
  setSession(data);
  return data.access_token;
}

interface RequestOpts {
  method?: string;
  body?: unknown;
}

// authFetch attaches the bearer token and refreshes once on a 401.
async function authFetch(
  path: string,
  init: RequestInit = {},
): Promise<Response> {
  const headers: Record<string, string> = {
    ...(init.headers as Record<string, string> | undefined),
    ...(accessToken ? { Authorization: `Bearer ${accessToken}` } : {}),
  };
  const send = () =>
    fetch(`${API_URL}${path}`, { ...init, headers, credentials: 'include' });
  let res = await send();
  if (res.status === 401) {
    const token = await refreshAccess();
    if (token) {
      headers['Authorization'] = `Bearer ${token}`;
      res = await send();
    }
  }
  return res;
}

async function request<T>(path: string, opts: RequestOpts = {}): Promise<T> {
  const headers: Record<string, string> = {};
  if (opts.body !== undefined) headers['Content-Type'] = 'application/json';
  const res = await authFetch(path, {
    method: opts.method ?? 'GET',
    headers,
    body: opts.body !== undefined ? JSON.stringify(opts.body) : undefined,
  });
  if (!res.ok) throw new ApiError(res.status, await errorMessage(res));
  if (res.status === 204) return null as T;
  return (await res.json()) as T;
}

async function errorMessage(res: Response): Promise<string> {
  if (res.status === 429) {
    return 'Too many requests — please wait a moment and try again.';
  }
  try {
    const data = (await res.json()) as { error?: string };
    if (data.error) return data.error;
  } catch {
    // no JSON body
  }
  return `request failed (${res.status})`;
}

// One-time credentials must never be retried through authFetch.
function login(path: string, body: Record<string, string>): Promise<void> {
  return withSessionLock(async () => {
    const res = await fetch(API_URL + path, {
      method: 'POST',
      credentials: 'include',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify(body),
    });
    if (!res.ok) throw new ApiError(res.status, await errorMessage(res));
    setSession(await res.json());
  });
}

export function loginWithGoogle(code: string): Promise<void> {
  return login('/api/google', { code });
}

export async function requestMagicLink(email: string): Promise<void> {
  await request<{ status: string }>('/api/magic/request', {
    method: 'POST',
    body: { email },
  });
}

export function verifyMagicLink(token: string): Promise<void> {
  return login('/api/magic/verify', { token });
}

export function logout(): Promise<void> {
  return withSessionLock(async () => {
    const res = await fetch(`${API_URL}/api/logout`, {
      method: 'POST',
      credentials: 'include',
    });
    if (!res.ok) throw new ApiError(res.status, await errorMessage(res));
    clearSession();
  });
}

export function me(): Promise<User> {
  return request<User>('/api/me');
}

export async function exportAccount(): Promise<Blob> {
  const res = await authFetch('/api/account/export');
  if (!res.ok) throw new ApiError(res.status, await errorMessage(res));
  return res.blob();
}

export async function deleteAccount(confirmEmail: string): Promise<void> {
  await request<null>('/api/account', {
    method: 'DELETE',
    body: { confirm_email: confirmEmail },
  });
  // Account deletion already invalidates the cookie and all refresh tokens.
  clearSession();
  onUnauthorized?.();
}

export interface Usage {
  used: number;
  budget: number;
}

export function getUsage(): Promise<Usage> {
  return request<Usage>('/api/usage');
}

export interface Conversation {
  id: number;
  title: string;
  created_at: string;
  updated_at: string;
}

export interface RunNode {
  id: string;
  parent_id: string | null;
  type: 'reasoning' | 'text' | 'tool' | 'compaction';
  text?: string;
  name?: string;
  input?: unknown;
  output?: unknown;
}

export interface RunTrace {
  version: number;
  nodes: RunNode[];
}

export interface Message {
  id: number;
  role: string;
  content: string;
  created_at: string;
  trace?: RunTrace | null;
  feedback?: { rating: -1 | 1 } | null;
}

export function listConversations(): Promise<Conversation[]> {
  return request<Conversation[]>('/api/conversations');
}

export function createConversation(): Promise<Conversation> {
  return request<Conversation>('/api/conversations', { method: 'POST' });
}

export async function renameConversation(
  id: number,
  title: string,
): Promise<void> {
  await request<null>(`/api/conversations/${id}`, {
    method: 'PATCH',
    body: { title },
  });
}

export async function deleteConversation(id: number): Promise<void> {
  await request<null>(`/api/conversations/${id}`, { method: 'DELETE' });
}

export async function sendFeedback(
  messageId: number,
  rating: -1 | 1,
  comment?: string,
): Promise<void> {
  await request<null>(`/api/messages/${messageId}/feedback`, {
    method: 'POST',
    body: { rating, comment: comment ?? '' },
  });
}

export async function clearFeedback(messageId: number): Promise<void> {
  await request<null>(`/api/messages/${messageId}/feedback`, {
    method: 'DELETE',
  });
}

export function getMessages(id: number): Promise<Message[]> {
  return request<Message[]>(`/api/conversations/${id}/messages`);
}

export interface SSEEvent {
  event: string;
  data: string;
}

function parseFrame(frame: string): SSEEvent | null {
  let event = '';
  let data = '';
  for (const line of frame.split('\n')) {
    if (line.startsWith('event:')) event = line.slice(6).trim();
    else if (line.startsWith('data:')) data = line.slice(5).trim();
  }
  if (!event) return null;
  return { event, data };
}

export function parseSSE(buffer: string): { events: SSEEvent[]; rest: string } {
  const events: SSEEvent[] = [];
  let rest = buffer;
  let idx: number;
  while ((idx = rest.indexOf('\n\n')) !== -1) {
    const frame = rest.slice(0, idx);
    rest = rest.slice(idx + 2);
    const ev = parseFrame(frame);
    if (ev) events.push(ev);
  }
  return { events, rest };
}

export interface StreamHandlers {
  onNode: (node: RunNode) => void;
  onDelta: (id: string, text: string) => void;
  onNodeEnd: (id: string, output: unknown) => void;
  onDone: (messageId: number) => void;
  onTitle: (title: string) => void;
  onError: (message: string) => void;
}

export async function sendMessage(
  id: number,
  content: string,
  handlers: StreamHandlers,
  signal?: AbortSignal,
): Promise<void> {
  let completed = false;
  try {
    const res = await authFetch(`/api/conversations/${id}/messages`, {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ content }),
      signal,
    });
    if (!res.ok || !res.body) {
      handlers.onError(await errorMessage(res));
      return;
    }

    const reader = res.body.getReader();
    const decoder = new TextDecoder();
    let buffer = '';
    for (;;) {
      const { value, done } = await reader.read();
      if (done) break;
      buffer += decoder.decode(value, { stream: true });
      const parsed = parseSSE(buffer);
      buffer = parsed.rest;
      for (const ev of parsed.events) {
        const payload = ev.data ? JSON.parse(ev.data) : {};
        switch (ev.event) {
          case 'node':
            handlers.onNode(payload as RunNode);
            break;
          case 'delta':
            handlers.onDelta(payload.id, payload.text);
            break;
          case 'node_end':
            handlers.onNodeEnd(payload.id, payload.output);
            break;
          case 'done':
            completed = true;
            handlers.onDone(payload.message_id);
            break;
          case 'title':
            handlers.onTitle(payload.title);
            break;
          case 'error':
            return handlers.onError(payload.error);
        }
      }
    }
  } catch (e) {
    if (e instanceof DOMException && e.name === 'AbortError') return;
  }
  if (!completed && !signal?.aborted) handlers.onError('Response interrupted.');
}
