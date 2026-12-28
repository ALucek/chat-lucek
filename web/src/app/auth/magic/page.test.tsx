import { it, expect, vi, beforeEach } from 'vitest';
import { render, screen, waitFor } from '@testing-library/react';
import MagicPage from './page';

const replace = vi.fn();
const verifyMagicLink = vi.fn();
vi.mock('next/navigation', () => ({ useRouter: () => ({ replace }) }));
vi.mock('@/lib/auth-context', () => ({ useAuth: () => ({ verifyMagicLink }) }));

beforeEach(() => vi.resetAllMocks());

it.each(['#token=abc', '?token=abc'])(
  'clears %s and redeems once',
  async (suffix) => {
    history.replaceState(null, '', '/auth/magic' + suffix);
    verifyMagicLink.mockResolvedValue(undefined);
    render(<MagicPage />, { reactStrictMode: true });
    expect(location.href).toBe(location.origin + '/auth/magic');
    expect(verifyMagicLink).toHaveBeenCalledExactlyOnceWith('abc');
    await waitFor(() => expect(replace).toHaveBeenCalledWith('/'));
  },
);

it('clears expired tokens even when verification fails', async () => {
  history.replaceState(null, '', '/auth/magic#token=expired');
  verifyMagicLink.mockRejectedValue(new Error('expired'));
  render(<MagicPage />);
  expect(await screen.findByRole('alert')).toBeInTheDocument();
  expect(location.hash).toBe('');
  expect(replace).not.toHaveBeenCalled();
});
