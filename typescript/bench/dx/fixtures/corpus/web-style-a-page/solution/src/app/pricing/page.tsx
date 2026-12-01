import { page } from '@putnami/web';
import styles from './pricing.module.css';

export default page().render(function PricingPage() {
  return (
    <main>
      <h1 className='text-3xl font-bold'>Pricing</h1>
      <div className={styles.card}>Pro plan</div>
    </main>
  );
});
