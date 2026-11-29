import { Link, layout, Outlet } from '@putnami/web';
import './global.css';

export default layout().render(function RootLayout() {
  return (
    <div className='shell'>
      <nav>
        <Link to='/'>Home</Link> <Link to='/about'>About</Link> <Link to='/plain'>Plain</Link>
      </nav>
      <Outlet />
    </div>
  );
});
