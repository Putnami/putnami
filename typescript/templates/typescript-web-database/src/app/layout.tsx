import { layout, Outlet } from '@putnami/web';
import './styles.css';

export default layout().render(function RootLayout() {
  return (
    <>
      <header className='site-header'>
        <a href='/' className='site-name'>
          Putnami
        </a>
        <nav className='site-nav'>
          <a href='/'>Items</a>
          <a href='/tags'>Tags</a>
        </nav>
      </header>
      <main className='site-main'>
        <Outlet />
      </main>
    </>
  );
});
