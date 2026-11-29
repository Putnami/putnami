import { notFound } from '@putnami/web';
import './not-found.css';

export default notFound().render(function NotFound() {
  return <h1 className='nf'>Nothing here</h1>;
});
