import { memo } from 'react';
import type { ChatMessage } from '@/lib/messages-context';
import { buildTree, answerText } from '@/lib/run-log';
import { Markdown } from './markdown';
import { NodeRow } from './turn/node-row';
import { MessageActions } from './message-actions';

type RateMessage = (messageId: number, rating: -1 | 1 | null) => void;

const AssistantMessage = memo(function AssistantMessage({
  m,
  onRateMessage,
}: {
  m: ChatMessage;
  onRateMessage?: RateMessage;
}) {
  const tree = m.nodes && m.nodes.length > 0 ? buildTree(m.nodes) : null;
  const last = tree?.[tree.length - 1];
  const caretId = last?.type === 'text' ? last.id : undefined;
  return (
    <>
      <div className="border-border bg-surface-muted flex w-full flex-col gap-2.5 rounded-[var(--radius)] border px-4 py-3">
        {tree ? (
          tree.map((n) => (
            <NodeRow
              key={n.id}
              node={n}
              turnStreaming={m.streaming}
              caret={m.streaming && n.id === caretId}
            />
          ))
        ) : (
          <div className="markdown text-fg max-w-full min-w-0 text-sm break-words">
            <Markdown>{m.content}</Markdown>
            {m.streaming && (
              <span className="animate-blink" aria-hidden="true">
                ▍
              </span>
            )}
          </div>
        )}
      </div>
      {!m.streaming && (
        <MessageActions
          messageId={m.id}
          content={m.nodes?.length ? answerText(m.nodes) : m.content}
          initialRating={m.feedback?.rating ?? null}
          onRate={(r) => onRateMessage?.(m.id, r)}
        />
      )}
    </>
  );
});

export function MessageList({
  messages,
  onRateMessage,
}: {
  messages: ChatMessage[];
  onRateMessage?: RateMessage;
}) {
  return (
    <ul
      aria-live="polite"
      className="mx-auto flex max-w-2xl flex-col px-4 py-5 sm:px-5 sm:py-7"
    >
      {messages.map((m, i) => {
        const isUser = m.role === 'user';
        const topGap = i === 0 ? '' : isUser ? 'mt-1' : 'mt-4';
        return (
          <li
            key={m.id}
            className={`flex flex-col gap-1.5 ${isUser ? 'items-end' : 'items-start'} ${topGap}`}
          >
            {isUser ? (
              <span className="border-border bg-surface-muted text-fg max-w-[80%] min-w-0 rounded-[var(--radius)] border px-3 py-2 text-sm break-words whitespace-pre-wrap">
                {m.content}
              </span>
            ) : (
              <AssistantMessage m={m} onRateMessage={onRateMessage} />
            )}
          </li>
        );
      })}
    </ul>
  );
}
