import { describe, it, expect, vi, beforeEach } from 'vitest';
import {
  render,
  renderHook,
  act,
  screen,
  waitFor,
} from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { useState } from 'react';
import { MessagesProvider, useMessages, useSendNew } from './messages-context';
import * as api from './api';
import { ApiError, type Message, type StreamHandlers } from './api';

const { patchConversation, create } = vi.hoisted(() => ({
  patchConversation: vi.fn(),
  create: vi.fn(),
}));

vi.mock('./api', async (importOriginal) => {
  const actual = await importOriginal<typeof import('./api')>();
  return { ...actual, getMessages: vi.fn(), sendMessage: vi.fn() };
});
vi.mock('./conversations-context', () => ({
  useConversationsContext: () => ({ patchConversation, create }),
}));

const { refreshUsage } = vi.hoisted(() => ({ refreshUsage: vi.fn() }));
vi.mock('./usage-context', () => ({
  useUsage: () => ({ used: null, budget: null, refresh: refreshUsage }),
}));

function wrapper({ children }: { children: React.ReactNode }) {
  return <MessagesProvider>{children}</MessagesProvider>;
}

const mA: Message[] = [{ id: 1, role: 'user', content: 'A', created_at: 't' }];

beforeEach(() => {
  vi.mocked(api.getMessages).mockReset();
  vi.mocked(api.sendMessage).mockReset();
  patchConversation.mockReset();
  create.mockReset();
  refreshUsage.mockReset();
});

describe('useMessages (store)', () => {
  it('loads messages for the id', async () => {
    vi.mocked(api.getMessages).mockResolvedValue(mA);
    const { result } = renderHook(({ id }) => useMessages(id), {
      initialProps: { id: 1 },
      wrapper,
    });
    await waitFor(() => expect(result.current.loading).toBe(false));
    expect(result.current.messages).toEqual(mA);
  });

  it('sets notFound on a 404', async () => {
    vi.mocked(api.getMessages).mockRejectedValue(
      new ApiError(404, 'conversation not found'),
    );
    const { result } = renderHook(({ id }) => useMessages(id), {
      initialProps: { id: 99 },
      wrapper,
    });
    await waitFor(() => expect(result.current.loading).toBe(false));
    expect(result.current.notFound).toBe(true);
  });

  it('sendNew creates a conversation, returns its id, and starts the stream', async () => {
    create.mockResolvedValue({
      id: 5,
      title: '',
      created_at: 't',
      updated_at: 't',
    });
    vi.mocked(api.sendMessage).mockResolvedValue(undefined);
    const { result } = renderHook(() => useSendNew(), { wrapper });
    let newId: number | undefined;
    await act(async () => {
      newId = await result.current('hello');
    });
    expect(create).toHaveBeenCalled();
    expect(newId).toBe(5);
    expect(api.sendMessage).toHaveBeenCalledWith(
      5,
      'hello',
      expect.anything(),
      expect.anything(),
    );
  });

  it('batches deltas per frame and commits the last chunk immediately', async () => {
    vi.mocked(api.getMessages).mockResolvedValue(mA);
    const { result } = renderHook(() => useMessages(1), { wrapper });
    await waitFor(() => expect(result.current.loading).toBe(false));
    const previous = result.current.messages[0];

    vi.useFakeTimers();
    try {
      act(() => {
        void result.current.send('hi');
      });
      const handlers = vi.mocked(api.sendMessage).mock.calls[0][2];
      expect(result.current.messages[1]).toMatchObject({
        role: 'user',
        content: 'hi',
      });
      const draft = result.current.messages[2];
      act(() => {
        handlers.onNode({ id: 'a', parent_id: null, type: 'text' });
        handlers.onDelta('a', 'Hel');
        handlers.onDelta('a', 'lo');
      });
      expect(result.current.messages[2]).toBe(draft);
      act(() => {
        vi.advanceTimersToNextFrame();
      });
      const partial = result.current.messages[2];
      expect(partial.nodes?.[0].text).toBe('Hello');

      act(() => {
        handlers.onDelta('a', '!');
        handlers.onDone(42);
      });
      expect(result.current.messages[2]).toMatchObject({
        id: 42,
        streaming: false,
        nodes: [{ id: 'a', text: 'Hello!' }],
      });
      expect(partial.nodes?.[0].text).toBe('Hello');
      expect(result.current.messages[0]).toBe(previous);
      expect(result.current.sending).toBe(false);
      expect(refreshUsage).toHaveBeenCalledOnce();
    } finally {
      vi.useRealTimers();
    }
  });

  it('send forwards a title event to patchConversation', async () => {
    vi.mocked(api.getMessages).mockResolvedValue([]);
    vi.mocked(api.sendMessage).mockImplementation(
      async (_id, _content, h: StreamHandlers) => {
        h.onDone(7);
        h.onTitle('My title');
      },
    );
    const { result } = renderHook(({ id }) => useMessages(id), {
      initialProps: { id: 3 },
      wrapper,
    });
    await waitFor(() => expect(result.current.loading).toBe(false));
    await act(async () => {
      await result.current.send('hi');
    });
    expect(patchConversation).toHaveBeenCalledWith(3, { title: 'My title' });
  });

  it('send removes the assistant bubble and sets error on failure', async () => {
    vi.mocked(api.getMessages).mockResolvedValue([]);
    vi.mocked(api.sendMessage).mockImplementation(
      async (_id, _content, h: StreamHandlers) => {
        h.onError('stream failed');
      },
    );
    const { result } = renderHook(({ id }) => useMessages(id), {
      initialProps: { id: 1 },
      wrapper,
    });
    await waitFor(() => expect(result.current.loading).toBe(false));
    await act(async () => {
      await result.current.send('hi');
    });
    expect(result.current.messages).toEqual([
      { id: -1, role: 'user', content: 'hi', created_at: '' },
    ]);
    expect(result.current.error).toBe('stream failed');
    expect(result.current.sending).toBe(false);
  });

  it('ignores late events from a stopped reply after a new send', async () => {
    vi.mocked(api.getMessages).mockResolvedValue([]);
    const { result } = renderHook(() => useMessages(1), { wrapper });
    await waitFor(() => expect(result.current.loading).toBe(false));
    act(() => {
      void result.current.send('hi');
    });
    const [, , first, signal] = vi.mocked(api.sendMessage).mock.calls[0];
    act(() => {
      first.onNode({ id: 'a', parent_id: null, type: 'text' });
      result.current.stop();
    });
    expect(signal?.aborted).toBe(true);
    expect(result.current.sending).toBe(false);
    expect(result.current.messages).toEqual([
      { id: -1, role: 'user', content: 'hi', created_at: '' },
    ]);
    act(() => {
      void result.current.send('again');
      first.onDelta('a', 'late');
      first.onDone(42);
    });
    expect(result.current.sending).toBe(true);
    expect(result.current.messages).toHaveLength(3);
    expect(refreshUsage).not.toHaveBeenCalled();
  });

  it('keeps streaming into the store after the consuming component unmounts', async () => {
    vi.mocked(api.getMessages).mockResolvedValue([]);
    let captured: StreamHandlers | null = null;
    vi.mocked(api.sendMessage).mockImplementation(
      async (_id, _content, h: StreamHandlers) => {
        captured = h;
        return new Promise<void>(() => {}); // stays open
      },
    );

    function Starter() {
      const { send } = useMessages(1);
      return <button onClick={() => void send('hi')}>start</button>;
    }
    function Probe() {
      const { messages } = useMessages(1);
      const text = messages
        .flatMap((m) => m.nodes ?? [])
        .map((n) => n.text ?? '')
        .join('');
      return <div data-testid="probe">{text}</div>;
    }
    function Harness() {
      const [mounted, setMounted] = useState(true);
      return (
        <MessagesProvider>
          <Starter />
          {mounted && <Probe />}
          <button onClick={() => setMounted(false)}>unmount</button>
          <button onClick={() => setMounted(true)}>remount</button>
        </MessagesProvider>
      );
    }

    render(<Harness />);
    await userEvent.click(screen.getByText('start'));
    await waitFor(() => expect(captured).not.toBeNull());

    act(() =>
      captured!.onNode({ id: 'a:text', parent_id: null, type: 'text' }),
    );
    act(() => captured!.onDelta('a:text', 'par'));
    await waitFor(() =>
      expect(screen.getByTestId('probe')).toHaveTextContent('par'),
    );

    await userEvent.click(screen.getByText('unmount')); // "navigate away"
    expect(screen.queryByTestId('probe')).toBeNull();

    // stream keeps updating the store while the consumer is unmounted
    act(() => captured!.onDelta('a:text', 'tial'));
    act(() => captured!.onDone(9));

    await userEvent.click(screen.getByText('remount')); // "navigate back"
    expect(screen.getByTestId('probe')).toHaveTextContent('partial');
  });
});
