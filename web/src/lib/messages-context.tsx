'use client';

import {
  createContext,
  useCallback,
  useContext,
  useEffect,
  useRef,
  useState,
} from 'react';
import {
  type Message,
  type RunNode,
  getMessages,
  sendMessage,
  ApiError,
} from './api';
import { useConversationsContext } from './conversations-context';
import { useUsage } from './usage-context';

export type ChatMessage = Message & { streaming?: boolean; nodes?: RunNode[] };

function hydrate(m: Message): ChatMessage {
  return m.trace?.version === 2 ? { ...m, nodes: m.trace.nodes } : m;
}

interface ConvState {
  messages: ChatMessage[];
  draft?: ChatMessage;
  loading: boolean;
  error: string | null;
  notFound: boolean;
}

const EMPTY: ConvState = {
  messages: [],
  loading: false,
  error: null,
  notFound: false,
};
const LOADING = { ...EMPTY, loading: true };

interface MessagesValue {
  byId: Record<number, ConvState>;
  load: (id: number) => void;
  send: (id: number, content: string) => Promise<void>;
  sendNew: (content: string) => Promise<number>;
  stop: (id: number) => void;
  setFeedback: (
    convId: number,
    messageId: number,
    rating: -1 | 1 | null,
  ) => void;
}

const MessagesContext = createContext<MessagesValue | null>(null);

export function MessagesProvider({ children }: { children: React.ReactNode }) {
  const [byId, setById] = useState<Record<number, ConvState>>({});
  const { patchConversation, create } = useConversationsContext();
  const { refresh: refreshUsage } = useUsage();
  const controllers = useRef(new Map<number, AbortController>());
  const loaded = useRef(new Set<number>());
  const tempId = useRef(0);

  const patch = useCallback(
    (id: number, fn: (s: ConvState) => ConvState) =>
      setById((prev) => ({ ...prev, [id]: fn(prev[id] ?? EMPTY) })),
    [],
  );

  const load = useCallback(
    (id: number) => {
      if (loaded.current.has(id)) return;
      loaded.current.add(id);
      patch(id, () => LOADING);
      getMessages(id)
        .then((messages) =>
          patch(id, () => ({ ...EMPTY, messages: messages.map(hydrate) })),
        )
        .catch((e) => {
          loaded.current.delete(id);
          const notFound = e instanceof ApiError && e.status === 404;
          patch(id, () => ({
            ...EMPTY,
            error: notFound ? null : 'Couldn’t load messages',
            notFound,
          }));
        });
    },
    [patch],
  );

  async function send(id: number, content: string) {
    if (controllers.current.has(id)) return;
    const controller = new AbortController();
    controllers.current.set(id, controller);
    const user = {
      id: --tempId.current,
      role: 'user',
      content,
      created_at: '',
    };
    const draft = {
      id: --tempId.current,
      role: 'assistant',
      content: '',
      created_at: '',
      streaming: true,
    };
    patch(id, (s) => ({
      ...s,
      error: null,
      messages: [...s.messages, user],
      draft,
    }));

    // Replace nodes by ID so previously rendered snapshots stay immutable.
    const nodes = new Map<string, RunNode>();
    let frame: number | undefined;
    function update(node: RunNode) {
      if (controllers.current.get(id) !== controller) return;
      nodes.set(node.id, node);
      frame ??= requestAnimationFrame(() => {
        frame = undefined;
        const snapshot = { ...draft, nodes: [...nodes.values()] };
        patch(id, (s) => ({ ...s, draft: snapshot }));
      });
    }

    function finish(messageId?: number, error: string | null = null) {
      if (controllers.current.get(id) !== controller) return;
      controllers.current.delete(id);
      if (frame !== undefined) cancelAnimationFrame(frame);
      const reply =
        messageId === undefined
          ? null
          : {
              ...draft,
              id: messageId,
              streaming: false,
              nodes: [...nodes.values()],
            };
      patch(id, (s) => ({
        ...s,
        error,
        draft: undefined,
        messages: reply ? [...s.messages, reply] : s.messages,
      }));
      if (reply) refreshUsage();
    }

    controller.signal.onabort = () => finish();
    await sendMessage(
      id,
      content,
      {
        onNode: update,
        onDelta(nodeId, text) {
          const node = nodes.get(nodeId);
          if (node) update({ ...node, text: (node.text ?? '') + text });
        },
        onNodeEnd(nodeId, output) {
          const node = nodes.get(nodeId);
          if (node) update({ ...node, output });
        },
        onDone: finish,
        onTitle: (title) => patchConversation(id, { title }),
        onError: (message) => finish(undefined, message),
      },
      controller.signal,
    );
  }

  async function sendNew(content: string) {
    const { id } = await create();
    loaded.current.add(id);
    void send(id, content);
    return id;
  }

  function stop(id: number) {
    controllers.current.get(id)?.abort();
  }

  const setFeedback = useCallback<MessagesValue['setFeedback']>(
    (convId, messageId, rating) =>
      patch(convId, (s) => ({
        ...s,
        messages: s.messages.map((m) =>
          m.id === messageId
            ? { ...m, feedback: rating === null ? undefined : { rating } }
            : m,
        ),
      })),
    [patch],
  );

  return (
    <MessagesContext.Provider
      value={{ byId, load, send, sendNew, stop, setFeedback }}
    >
      {children}
    </MessagesContext.Provider>
  );
}

function useMessagesContext() {
  const ctx = useContext(MessagesContext);
  if (!ctx) throw new Error('Missing MessagesProvider');
  return ctx;
}

export function useMessages(id: number) {
  const { byId, load, send, stop } = useMessagesContext();
  useEffect(() => {
    load(id);
  }, [id, load]);

  const { messages, draft, ...state } = byId[id] ?? LOADING;
  return {
    ...state,
    messages: draft ? [...messages, draft] : messages,
    sending: !!draft,
    send: (content: string) => send(id, content),
    stop: () => stop(id),
  };
}

export function useSendNew() {
  return useMessagesContext().sendNew;
}

export function useSetFeedback(id: number) {
  const { setFeedback } = useMessagesContext();
  return useCallback(
    (messageId: number, rating: -1 | 1 | null) =>
      setFeedback(id, messageId, rating),
    [id, setFeedback],
  );
}
