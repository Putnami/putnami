import { page } from '@putnami/web';

const docs = [
  {
    href: 'https://putnami.dev/docs/getting-started',
    label: 'Getting Started',
    desc: 'Set up your first project in minutes',
  },
  {
    href: 'https://putnami.dev/docs/how-to/build-a-web-app',
    label: 'Build a Web App',
    desc: 'React SSR with file-based routing',
  },
  {
    href: 'https://putnami.dev/docs/how-to/build-an-api-service',
    label: 'Build an API',
    desc: 'Type-safe endpoints with validation',
  },
  {
    href: 'https://putnami.dev/docs/frameworks/typescript/forms-and-actions',
    label: 'Forms & Actions',
    desc: 'Server-side form handling',
  },
  {
    href: 'https://putnami.dev/docs/tooling-&-workspace/cli',
    label: 'CLI commands',
    desc: 'Workspace commands and tooling',
  },
];

export default page().render(function HomePage() {
  return (
    <>
      <h1>Welcome to Putnami</h1>
      <p>Your React application is up and running. Edit src/app/page.tsx to change this page.</p>
      <h2>Documentation</h2>
      <ul>
        {docs.map((doc) => (
          <li key={doc.href}>
            <a href={doc.href} target='_blank' rel='noopener noreferrer'>
              {doc.label}
            </a>{' '}
            {doc.desc}
          </li>
        ))}
      </ul>
    </>
  );
});
