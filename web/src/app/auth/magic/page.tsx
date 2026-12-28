'use client';

import { useEffect, useRef, useState } from 'react';
import { useRouter } from 'next/navigation';
import Link from 'next/link';
import { useAuth } from '@/lib/auth-context';
import { Wordmark } from '@/components/wordmark';

export default function MagicPage() {
  const { verifyMagicLink } = useAuth();
  const router = useRouter();
  const [error, setError] = useState(false);
  const started = useRef(false);

  useEffect(() => {
    if (started.current) return;
    started.current = true;
    // Accept query links already in inboxes during rollout.
    const { hash, search, pathname } = window.location;
    const token = new URLSearchParams(hash.slice(1) || search).get('token');
    window.history.replaceState(null, '', pathname);
    const verification = token
      ? verifyMagicLink(token)
      : Promise.reject(new Error('Missing token'));
    verification.then(() => router.replace('/')).catch(() => setError(true));
  }, [router, verifyMagicLink]);

  return (
    <main className="bg-bg flex min-h-dvh items-center justify-center p-6">
      <div className="flex flex-col items-center gap-6">
        <Wordmark />
        {error ? (
          <>
            <p role="alert" className="text-danger text-sm">
              This sign in link is invalid or expired.
            </p>
            <Link href="/login" className="text-sm underline">
              Back to sign in
            </Link>
          </>
        ) : (
          <p className="text-subtle text-sm">Signing you in…</p>
        )}
      </div>
    </main>
  );
}
