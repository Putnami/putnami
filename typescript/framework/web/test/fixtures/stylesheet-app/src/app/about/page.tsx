import { page } from '@putnami/web';
import './about.css';

export default page().render(function AboutPage() {
  return <h1 className='about-heading'>About</h1>;
});
