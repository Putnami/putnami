// src/app/not-found.tsx
import { notFound } from '@putnami/web';

export default notFound().render(function NotFoundPage() {
  return <h1>Page not found</h1>;
});
