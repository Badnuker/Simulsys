import '@testing-library/jest-dom/vitest';
import { cleanup } from '@testing-library/react';
import { afterEach } from 'vitest';

afterEach(() => {
  cleanup();
  window.localStorage.clear();
  document.cookie = 'simulsys_csrf=; expires=Thu, 01 Jan 1970 00:00:00 GMT; path=/';
  document.documentElement.removeAttribute('data-theme');
  document.documentElement.lang = 'zh-CN';
});
