import { Link, layout, Outlet } from '@putnami/web';

export default layout().render(function Layout() {
  return (
    <main>
      <nav>
        <Link to='/'>Home</Link> <Link to='/posts'>Posts</Link>
      </nav>
      <Outlet />
    </main>
  );
});
