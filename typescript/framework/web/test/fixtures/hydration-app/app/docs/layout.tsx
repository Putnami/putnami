import { layout, Outlet } from '@putnami/web';

export default layout().render(function DocsLayout() {
  return (
    <article data-testid='docs-layout'>
      <Outlet />
    </article>
  );
});
