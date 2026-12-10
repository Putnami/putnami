// A page entry that imports React from the React file: its hooks, a context it shares with a
// CommonJS dependency, and the client renderer. It renders `42 shared!` when one React runs.
import { useState } from 'react';
import { flushSync } from 'react-dom';
import { createRoot } from 'react-dom/client';
import { Theme, useTheme } from './theme.cjs';

function Label() {
  const theme = useTheme();
  const [count] = useState(42);
  return (
    <span>
      {count} {theme}
    </span>
  );
}

const root = document.getElementById('root') as HTMLElement;
flushSync(() => {
  createRoot(root).render(
    <Theme.Provider value='shared'>
      <Label />
    </Theme.Provider>,
  );
});
(globalThis as { __reactVendorRendered?: string }).__reactVendorRendered = root.textContent ?? '';
