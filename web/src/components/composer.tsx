'use client';

import { useEffect, useRef, useState } from 'react';
import { Button } from '@/components/ui/button';
import { autoSize } from '@/lib/autosize';

export function Composer({
  onSend,
  onStop,
  sending,
  captureTyping = false,
}: {
  onSend: (text: string) => void;
  onStop: () => void;
  sending: boolean;
  captureTyping?: boolean;
}) {
  const [text, setText] = useState('');
  const [expanded, setExpanded] = useState(false);
  const ref = useRef<HTMLTextAreaElement>(null);

  // Start typing anywhere (nothing else focused) and the keystroke lands here.
  useEffect(() => {
    if (!captureTyping) return;
    function focusOnType(e: KeyboardEvent) {
      const el = ref.current;
      if (!el || el.disabled) return;
      if (e.metaKey || e.ctrlKey || e.altKey || e.key.length !== 1) return;
      const active = document.activeElement;
      if (active && active !== document.body) return;
      // Insert the char ourselves so it lands at the end deterministically.
      e.preventDefault();
      el.focus();
      setText((prev) => prev + e.key);
    }
    document.addEventListener('keydown', focusOnType);
    return () => document.removeEventListener('keydown', focusOnType);
  }, [captureTyping]);

  function submit() {
    const trimmed = text.trim();
    if (!trimmed) return;
    onSend(trimmed);
    setText('');
    setExpanded(false);
    if (ref.current) ref.current.style.height = 'auto';
  }

  function onKeyDown(e: React.KeyboardEvent<HTMLTextAreaElement>) {
    if (e.key === 'Enter' && !e.shiftKey) {
      e.preventDefault();
      submit();
    } else if (e.key === 'Escape') {
      e.currentTarget.blur();
    }
  }

  return (
    <div className="border-border bg-surface flex min-h-[var(--bottombar-h)] items-end border-t px-3 pt-3 pb-[calc(0.75rem+env(safe-area-inset-bottom,0px))]">
      <div
        className={`mx-auto flex w-full max-w-2xl gap-2 ${expanded ? 'items-end' : 'items-center'}`}
      >
        <textarea
          ref={ref}
          value={text}
          onChange={(e) => {
            setText(e.target.value);
            setExpanded(autoSize(e.target));
          }}
          onKeyDown={onKeyDown}
          disabled={sending}
          rows={1}
          placeholder="Send a message…"
          className="border-border bg-surface text-fg placeholder:text-subtle focus-visible:border-accent max-h-40 w-full flex-1 resize-none overflow-x-hidden overflow-y-auto rounded-[var(--radius)] border px-3 py-2 text-base focus-visible:outline-none disabled:opacity-50 sm:text-sm"
        />
        {sending ? (
          <Button type="button" variant="ghost" onClick={onStop}>
            Stop
          </Button>
        ) : (
          <Button type="button" onClick={submit}>
            Send
          </Button>
        )}
      </div>
    </div>
  );
}
