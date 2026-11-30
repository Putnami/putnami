import { notFound } from '@putnami/web';
import { useEffect, useState } from 'react';

export default notFound().render(function DocsNotFoundPage() {
  const [hydrated, setHydrated] = useState(false);
  useEffect(() => setHydrated(true), []);
  return (
    <section data-testid='page' data-hydrated={String(hydrated)}>
      Docs not found
    </section>
  );
});
