import { layout, Outlet } from '@putnami/web';

export default layout().render(function RootLayout() {
  return (
    <main>
      <Outlet />
    </main>
  );
});
