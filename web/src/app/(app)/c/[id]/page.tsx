'use client';

import { useParams } from 'next/navigation';
import { useStickToBottom } from 'use-stick-to-bottom';
import { useMessages, useSetFeedback } from '@/lib/messages-context';
import { MessageList } from '@/components/message-list';
import { MessageListSkeleton } from '@/components/message-list-skeleton';
import { Composer } from '@/components/composer';
import { PlanDock } from '@/components/plan-dock';

export default function ConversationPage() {
  const params = useParams();
  const id = Number(params.id);
  const { messages, loading, error, notFound, send, sending, stop } =
    useMessages(id);
  const setFeedback = useSetFeedback(id);
  const { scrollRef, contentRef } = useStickToBottom({ initial: 'instant' });

  if (notFound)
    return <p className="text-muted p-6 text-sm">Conversation not found</p>;

  return (
    <div className="flex h-full flex-col">
      {loading ? (
        <div className="flex-1 overflow-hidden">
          <MessageListSkeleton />
        </div>
      ) : messages.length === 0 ? (
        <div className="flex flex-1 flex-col items-center justify-center gap-1 text-center">
          <p className="text-fg-strong text-sm">No messages yet</p>
          <p className="text-muted text-sm">
            Send a message below to get started.
          </p>
        </div>
      ) : (
        <div ref={scrollRef} className="flex-1 overflow-y-auto">
          <div ref={contentRef}>
            <MessageList messages={messages} onRateMessage={setFeedback} />
          </div>
        </div>
      )}
      {error && <p className="text-danger px-6 pb-4 text-sm">{error}</p>}
      <PlanDock
        nodes={messages.flatMap((m) => m.nodes ?? [])}
        running={sending}
      />
      <Composer onSend={send} onStop={stop} sending={sending} captureTyping />
    </div>
  );
}
