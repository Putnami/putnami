import { page } from '@putnami/web';
import styles from './page.module.css';

export default page().render(function HomePage() {
  return (
    <main>
      <h1 className={styles.title}>Home</h1>
      <p className={styles.card}>A card</p>
    </main>
  );
});
