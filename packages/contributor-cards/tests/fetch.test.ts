import { describe, expect, it } from 'vitest';

import { fetchContributions } from '../src/github/client';

describe('GitHub fetch', () => {
  it('refuses to issue cards without a token', async () => {
    const result = await fetchContributions({ token: null, fetchImpl: fetch });
    expect(result.ok).toBe(false);
    if (!result.ok) expect(result.reason).toBe('unauthenticated');
  });

  it('stops on a rate limit instead of returning a partial snapshot', async () => {
    const fetchImpl = (async () =>
      new Response(JSON.stringify({ message: 'rate limit' }), { status: 403 })) as typeof fetch;
    const result = await fetchContributions({ token: 'test-token', fetchImpl });
    expect(result.ok).toBe(false);
    if (!result.ok) expect(result.reason).toBe('rate_limited');
  });
});
