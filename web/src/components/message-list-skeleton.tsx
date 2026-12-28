// Placeholder turns: user bubble width, then the reply's text line widths.
const TURNS = [
  { user: 'w-[45%]', reply: ['w-full', 'w-[92%]', 'w-[64%]'] },
  { user: 'w-[60%]', reply: ['w-[96%]', 'w-full', 'w-[88%]', 'w-[40%]'] },
];

// One line of text-sm: a thin bar centered in the 20px line height.
function Line({ width }: { width: string }) {
  return (
    <div className="flex h-5 items-center">
      <div className={`bg-border/50 h-2.5 rounded-sm ${width}`} />
    </div>
  );
}

// MessageListSkeleton mirrors MessageList's column, bubbles and spacing, so
// the thread doesn't jump when messages load. Keep the two in sync. Borders are
// transparent: they hold the real bubbles' size without drawing an outline.
export function MessageListSkeleton() {
  return (
    <div
      aria-hidden="true"
      className="mx-auto flex max-w-2xl flex-col px-4 py-5 sm:px-5 sm:py-7"
    >
      {TURNS.map(({ user, reply }, i) => (
        <div key={i} className={`flex flex-col ${i === 0 ? '' : 'mt-1'}`}>
          <div
            className={`bg-surface-muted animate-pulse self-end rounded-[var(--radius)] border border-transparent px-3 py-2 ${user}`}
          >
            <Line width="w-full" />
          </div>
          <div className="bg-surface-muted mt-4 animate-pulse rounded-[var(--radius)] border border-transparent px-4 py-3">
            {reply.map((width, j) => (
              <Line key={j} width={width} />
            ))}
          </div>
          {/* the copy + thumbs row's space */}
          <div className="mt-1.5 h-7" />
        </div>
      ))}
    </div>
  );
}
