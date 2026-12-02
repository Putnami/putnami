// src/app/layout.tsx
import { Lang, layout, Outlet, Title } from '@putnami/web';

export default layout().render(function RootLayout() {
  return (
    <>
      <Lang>en</Lang>
      <Title>Reading list</Title>
      <header>
        <a href='/'>Reading list</a>
      </header>
      <main>
        <Outlet />
      </main>
    </>
  );
});
