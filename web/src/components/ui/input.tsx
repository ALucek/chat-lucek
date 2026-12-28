export function Input({
  className = '',
  ...props
}: React.InputHTMLAttributes<HTMLInputElement>) {
  return (
    <input
      className={`border-border bg-surface text-fg placeholder:text-subtle focus-visible:border-accent w-full rounded-[var(--radius)] border px-2 py-1 text-sm focus-visible:outline-none disabled:opacity-50 ${className}`}
      {...props}
    />
  );
}
