import { layout, Outlet } from '@putnami/web';
import './styles.css';

export default layout().render(function RootLayout() {
  return (
    <>
      <header className='site-header'>
        <a href='/' className='site-name'>
          Putnami
        </a>
      </header>
      <main className='site-main'>
        <Outlet />
      </main>
    </>
  );
});
