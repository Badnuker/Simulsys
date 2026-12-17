import { expect, it } from 'vitest';
import { shortId } from './format';

it('distinguishes submissions with the same UUIDv7 timestamp', () => {
  const first = '0194d501-1200-7000-8000-000012345678';
  const second = '0194d501-1200-7000-8000-000087654321';
  expect(shortId(first)).not.toBe(shortId(second));
});
